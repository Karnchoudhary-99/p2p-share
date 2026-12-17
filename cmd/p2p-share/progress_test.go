package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/swarm"
)

func TestFormatProgress(t *testing.T) {
	p := swarm.Progress{Have: 3, Total: 16, BytesHave: 192, BytesTotal: 1000}
	if got, want := formatProgress(p, 0, 0, false),
		"3/16 pieces (19.2%, 192 B/1000 B) --/s ETA --"; got != want {
		t.Errorf("unknown rate: got %q, want %q", got, want)
	}
	if got, want := formatProgress(p, 64, 13*time.Second, true),
		"3/16 pieces (19.2%, 192 B/1000 B) 64 B/s ETA 13s"; got != want {
		t.Errorf("known rate: got %q, want %q", got, want)
	}
	done := swarm.Progress{Have: 16, Total: 16, BytesHave: 1000, BytesTotal: 1000}
	if got := formatProgress(done, 500, 0, true); !strings.Contains(got, "100.0%") || !strings.HasSuffix(got, "ETA 0s") {
		t.Errorf("complete line = %q, want 100.0%% and ETA 0s", got)
	}
}

func TestHumanETA(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, "0s"},
		{400 * time.Millisecond, "<1s"},
		{13 * time.Second, "13s"},
		{59*time.Second + 600*time.Millisecond, "1m00s"},
		{90 * time.Second, "1m30s"},
		{59*time.Minute + 30*time.Second, "59m30s"},
		{time.Hour, "1h00m"},
		{2*time.Hour + 5*time.Minute, "2h05m"},
		{26 * time.Hour, "26h00m"},
	}
	for _, c := range cases {
		if got := humanETA(c.d); got != c.want {
			t.Errorf("humanETA(%v) = %q, want %q", c.d, got, c.want)
		}
	}
}

func TestProgressReporterThrottleAndFinal(t *testing.T) {
	var buf bytes.Buffer
	r := newProgressReporter(&buf, false)
	now := time.Unix(1000, 0)
	r.now = func() time.Time { return now }
	snap := func(have int) swarm.Progress {
		return swarm.Progress{Have: have, Total: 10, BytesHave: int64(have * 100), BytesTotal: 1000}
	}
	r.report(snap(1)) // first always prints
	r.report(snap(2)) // same instant: throttled
	now = now.Add(progressInterval - time.Millisecond)
	r.report(snap(3)) // still inside the interval: throttled
	if n := strings.Count(buf.String(), "\r"); n != 1 {
		t.Fatalf("printed %d lines inside throttle interval, want 1: %q", n, buf.String())
	}
	now = now.Add(time.Millisecond)
	r.report(snap(4)) // interval elapsed: prints
	if n := strings.Count(buf.String(), "\r"); n != 2 {
		t.Fatalf("printed %d lines after interval, want 2", n)
	}
	// The final snapshot prints even inside the interval: the
	// user must always see the completed line.
	r.report(snap(10))
	out := buf.String()
	if n := strings.Count(out, "\r"); n != 3 {
		t.Fatalf("printed %d lines with final, want 3", n)
	}
	if !strings.Contains(out, "10/10 pieces (100.0%") {
		t.Fatalf("final line missing from %q", out)
	}
}

func TestProgressReporterQuiet(t *testing.T) {
	var buf bytes.Buffer
	r := newProgressReporter(&buf, true)
	r.report(swarm.Progress{Have: 1, Total: 2, BytesHave: 50, BytesTotal: 100})
	r.report(swarm.Progress{Have: 2, Total: 2, BytesHave: 100, BytesTotal: 100})
	if buf.Len() != 0 {
		t.Fatalf("quiet reporter printed %q", buf.String())
	}
}

func TestProgressReporterPadsShorterLine(t *testing.T) {
	var buf bytes.Buffer
	r := newProgressReporter(&buf, false)
	now := time.Unix(1000, 0)
	r.now = func() time.Time { return now }
	// Long line first (big numbers), then a shorter complete
	// line: the redraw must pad over the old tail.
	r.report(swarm.Progress{Have: 999, Total: 1000, BytesHave: 999 << 20, BytesTotal: 1000 << 20})
	now = now.Add(time.Second)
	r.report(swarm.Progress{Have: 2, Total: 2, BytesHave: 100, BytesTotal: 100})
	lines := strings.Split(buf.String(), "\r")
	last := lines[len(lines)-1]
	if !strings.HasSuffix(last, " ") {
		t.Fatalf("shorter redraw not padded: %q", last)
	}
	if len(last) != len(lines[1]) {
		t.Fatalf("padded line len %d, want previous len %d", len(last), len(lines[1]))
	}
}
