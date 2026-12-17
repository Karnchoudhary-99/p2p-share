package main

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"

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
