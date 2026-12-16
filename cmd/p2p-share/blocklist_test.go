package main

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/swarm"
)

func writeBlocklist(t *testing.T, dir, text string) string {
	t.Helper()
	path := filepath.Join(dir, "blocked.txt")
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// A missing or malformed blocklist fails seed and get at startup,
// before any import, listen or dial.
func TestBlocklistFlagFailsFast(t *testing.T) {
	dir, src, man, _ := seedGoalFixture(t)
	bad := writeBlocklist(t, dir, "not-an-ip\n")
	for _, args := range [][]string{
		{"seed", "-blocklist", filepath.Join(dir, "missing.txt"), man, src},
		{"seed", "-blocklist", bad, man, src},
		{"get", "-blocklist", filepath.Join(dir, "missing.txt"), man},
		{"get", "-blocklist", bad, man},
	} {
		var out bytes.Buffer
		err := run(args, &out)
		if err == nil || !strings.Contains(err.Error(), "blocklist") {
			t.Fatalf("%v err = %v, want a blocklist startup error", args, err)
		}
	}
}

func TestReportBlocked(t *testing.T) {
	var out bytes.Buffer
	reportBlocked(&out, swarm.Stats{})
	if out.Len() != 0 {
		t.Fatalf("quiet stats printed %q, want nothing", out.String())
	}
	reportBlocked(&out, swarm.Stats{BlockedInbound: 2, BlockedOutbound: 1})
	if !strings.Contains(out.String(), "blocklist refused 2 inbound and 1 outbound") {
		t.Fatalf("report = %q", out.String())
	}
}

// A seeder with loopback blocklisted names the list at startup and
// turns a loopback client away unhandshaken; the summary counts it.
func TestSeedWithBlocklistRefusesLoopback(t *testing.T) {
	dir, src, man, _ := seedGoalFixture(t)
	list := writeBlocklist(t, dir, "127.0.0.0/8\n")
	out := &syncBuffer{}
	done := runAsync([]string{"seed", "-addr", "127.0.0.1:0", "-seed-time", "2s",
		"-blocklist", list,
		"-dir", filepath.Join(dir, "pieces"), man, src}, out)
	banner := waitForOutput(t, out, "seeding ")
	if !strings.Contains(banner, "blocklist: 1 blocked entry, 0 allow exception(s)") {
		t.Fatalf("banner does not name the blocklist:\\n%s", banner)
	}
	addr := outputAddr(t, banner)

	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Read(make([]byte, 64)); !errors.Is(err, io.EOF) {
		t.Fatalf("blocked client read err = %v, want EOF (closed unhandshaken)", err)
	}
	waitDone(t, done, out)
	if got := out.String(); !strings.Contains(got, "blocklist refused 1 inbound and 0 outbound") {
		t.Fatalf("summary does not count the refusal:\\n%s", got)
	}
}

// get with only a blocklisted peer fails and reports the refusal
// instead of downloading from it.
func TestGetWithBlocklistRefusesOnlyPeer(t *testing.T) {
	dir, src, man, _ := seedGoalFixture(t)
	list := writeBlocklist(t, dir, "127.0.0.0/8\n")

	seedOut := &syncBuffer{}
	seedDone := runAsync([]string{"seed", "-addr", "127.0.0.1:0", "-seed-time", "5s",
		"-dir", filepath.Join(dir, "seed-pieces"), man, src}, seedOut)
	addr := outputAddr(t, waitForOutput(t, seedOut, "seeding "))

	var out bytes.Buffer
	err := run([]string{"get", "-peer", addr, "-blocklist", list,
		"-dir", filepath.Join(dir, "get-pieces"),
		"-o", filepath.Join(dir, "copy.txt"), man}, &out)
	if err == nil {
		t.Fatalf("get from only a blocklisted peer succeeded:\\n%s", out.String())
	}
	if !strings.Contains(out.String(), "blocklist refused 0 inbound and 1 outbound") {
		t.Fatalf("failed get does not report the refusal:\\n%s", out.String())
	}
	if _, statErr := os.Stat(filepath.Join(dir, "copy.txt")); !os.IsNotExist(statErr) {
		t.Fatalf("output file exists after a refused download (stat err %v)", statErr)
	}
	_ = seedDone // seeder stops itself at its seed-time goal
}
