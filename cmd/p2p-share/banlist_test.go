package main

import (
	"bytes"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
	"github.com/Karnchoudhary-99/p2p-share/internal/peer"
	"github.com/Karnchoudhary-99/p2p-share/internal/swarm"
)

// A negative -ban-corrupt fails seed and get at startup, before
// any import, listen or dial.
func TestBanFlagFailsFast(t *testing.T) {
	dir, src, man, _ := seedGoalFixture(t)
	_ = dir
	for _, args := range [][]string{
		{"seed", "-ban-corrupt", "-1h", man, src},
		{"get", "-ban-corrupt", "-1h", man},
		{"seed", "-ban-corrupt", "banana", man, src},
		{"get", "-ban-corrupt", "banana", man},
	} {
		var out bytes.Buffer
		if err := run(args, &out); err == nil {
			t.Fatalf("%v succeeded, want a startup error", args)
		}
	}
}

func TestReportBans(t *testing.T) {
	var out bytes.Buffer
	reportBans(&out, swarm.Stats{})
	if out.Len() != 0 {
		t.Fatalf("quiet stats printed %q, want nothing", out.String())
	}
	reportBans(&out, swarm.Stats{PeersBanned: 1, BannedInbound: 2, BannedOutbound: 1})
	if !strings.Contains(out.String(),
		"peer bans: 1 corrupt sender(s) banned, 2 inbound and 1 outbound") {
		t.Fatalf("report = %q", out.String())
	}
}

// -ban-corrupt 0 is named at startup, so the operator can see
// banning is off; a custom duration is named too.
func TestSeedBanFlagBanner(t *testing.T) {
	dir, src, man, _ := seedGoalFixture(t)
	for _, tc := range []struct {
		value string
		want  string
	}{
		{"0", "peer bans: disabled"},
		{"15m", "peer bans: corrupt senders banned for 15m0s"},
	} {
		out := &syncBuffer{}
		done := runAsync([]string{"seed", "-addr", "127.0.0.1:0", "-seed-time", "1s",
			"-ban-corrupt", tc.value,
			"-dir", filepath.Join(dir, "pieces-"+tc.value), man, src}, out)
		banner := waitForOutput(t, out, "seeding ")
		if !strings.Contains(banner, tc.want) {
			t.Fatalf("-ban-corrupt %s banner missing %q:\n%s", tc.value, tc.want, banner)
		}
		if err := <-done; err != nil {
			t.Fatalf("seed -ban-corrupt %s: %v", tc.value, err)
		}
	}
}

// A seeder told to connect to a corrupt peer bans it and stops
// retrying instead of spamming the log until the ban expires;
// the summary names the ban.
func TestSeedStopsRetryingBannedPeer(t *testing.T) {
	dir, src, man, _ := seedGoalFixture(t)
	m, err := manifest.Load(man)
	if err != nil {
		t.Fatal(err)
	}
	root, err := peer.RootHashFromHex(m.RootHash)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			raw, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				id, err := peer.NewPeerID()
				if err != nil {
					raw.Close()
					return
				}
				c, err := peer.ExchangeHandshake(raw, root, id, 5*time.Second)
				if err != nil {
					return
				}
				defer c.Close()
				// One corrupt piece, unsolicited: proof, and a ban.
				_ = c.SendPiece(0, bytes.Repeat([]byte{0xee}, int(m.Pieces[0].Length)))
				for {
					if _, err := c.Recv(); err != nil {
						return
					}
				}
			}()
		}
	}()

	out := &syncBuffer{}
	done := runAsync([]string{"seed", "-addr", "127.0.0.1:0", "-seed-time", "3s",
		"-peer", ln.Addr().String(), "-no-pex",
		"-dir", filepath.Join(dir, "pieces"), man, src}, out)
	waitForOutput(t, out, "is banned for sending corrupt data; not connecting")
	waitDone(t, done, out)
	if !strings.Contains(out.String(), "peer bans: 1 corrupt sender(s) banned") {
		t.Fatalf("summary does not name the ban:\n%s", out.String())
	}
}
