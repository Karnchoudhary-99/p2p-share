package main

import (
	"bytes"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/swarm"
)

func TestConnLimitFlagsRejectInvalidValues(t *testing.T) {
	_, src, man, _ := seedGoalFixture(t)
	for _, args := range [][]string{
		{"seed", "-max-inbound", "-2", man, src},
		{"seed", "-max-inbound-per-ip", "-5", man, src},
		{"get", "-max-inbound", "-2", man},
		{"get", "-max-inbound-per-ip", "-5", man},
	} {
		var out bytes.Buffer
		err := run(args, &out)
		if err == nil || !strings.Contains(err.Error(), "-max-inbound") {
			t.Fatalf("%v err = %v, want a -max-inbound validation error", args, err)
		}
	}
}

func TestCapTextAndRefusedReport(t *testing.T) {
	if capText(0) != "unlimited" || capText(7) != "7" {
		t.Fatalf("capText(0)=%q capText(7)=%q, want unlimited/7", capText(0), capText(7))
	}
	var out bytes.Buffer
	reportInboundRefused(&out, swarm.Stats{})
	if out.Len() != 0 {
		t.Fatalf("quiet stats printed %q, want nothing", out.String())
	}
	reportInboundRefused(&out, swarm.Stats{InboundRefused: 3, MaxInbound: 10, MaxInboundPerIP: 0})
	if !strings.Contains(out.String(), "refused 3 connection(s)") ||
		!strings.Contains(out.String(), "10 total, unlimited per IP") {
		t.Fatalf("refused report = %q", out.String())
	}
}

// A seeder capped at one inbound connection says so up front and
// turns the second simultaneous client away unhandshaken.
func TestSeedWithMaxInboundOne(t *testing.T) {
	dir, src, man, _ := seedGoalFixture(t)
	out := &syncBuffer{}
	done := runAsync([]string{"seed", "-addr", "127.0.0.1:0", "-seed-time", "3s",
		"-max-inbound", "1", "-max-inbound-per-ip", "-1",
		"-dir", filepath.Join(dir, "pieces"), man, src}, out)
	banner := waitForOutput(t, out, "seeding ")
	if !strings.Contains(banner, "inbound connection limits: 1 total, unlimited per IP") {
		t.Fatalf("banner does not name the caps:\n%s", banner)
	}
	addr := outputAddr(t, banner)

	first, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if err := first.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := first.Read(make([]byte, 64)); err != nil {
		t.Fatalf("first client got no handshake bytes: %v", err)
	}

	second, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if err := second.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := second.Read(make([]byte, 64)); !errors.Is(err, io.EOF) {
		t.Fatalf("second client read err = %v, want EOF (refused by -max-inbound 1)", err)
	}
	waitDone(t, done, out)
	if !strings.Contains(out.String(), "inbound limits refused 1 connection(s)") {
		t.Fatalf("seed summary does not report the refusal:\n%s", out.String())
	}
}
