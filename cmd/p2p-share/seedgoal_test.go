package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
)

// syncBuffer is an io.Writer safe for a command running in a
// goroutine while the test reads its output so far.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func waitForOutput(t *testing.T, out *syncBuffer, want string) string {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(out.String(), want) {
			return out.String()
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("output never contained %q:\n%s", want, out.String())
	return ""
}

var listenAddrPattern = regexp.MustCompile(`on (127\.0\.0\.1:\d+)`)

func outputAddr(t *testing.T, output string) string {
	t.Helper()
	m := listenAddrPattern.FindStringSubmatch(output)
	if m == nil {
		t.Fatalf("no listen address in output:\n%s", output)
	}
	return m[1]
}

func runAsync(args []string, out *syncBuffer) <-chan error {
	done := make(chan error, 1)
	go func() { done <- run(args, out) }()
	return done
}

func waitDone(t *testing.T, done <-chan error, out *syncBuffer) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("command failed: %v\n%s", err, out.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatalf("command never stopped on its own:\n%s", out.String())
	}
}

func seedGoalFixture(t *testing.T) (dir, src, man string, data []byte) {
	t.Helper()
	dir = t.TempDir()
	data = bytes.Repeat([]byte("seed-goal!"), 1280) // 12800 bytes
	src = filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatal(err)
	}
	man = filepath.Join(dir, "hello.manifest.json")
	var out bytes.Buffer
	if err := run([]string{"manifest", "-piece-size", "128", "-o", man, src}, &out); err != nil {
		t.Fatal(err)
	}
	return dir, src, man, data
}

// seed -seed-time stops itself, gracefully, with the reason named.
func TestSeedStopsItselfAtSeedTime(t *testing.T) {
	dir, src, man, _ := seedGoalFixture(t)
	out := &syncBuffer{}
	done := runAsync([]string{"seed", "-addr", "127.0.0.1:0", "-seed-time", "300ms",
		"-dir", filepath.Join(dir, "pieces"), man, src}, out)
	waitDone(t, done, out)
	got := out.String()
	if !strings.Contains(got, "until 300ms") {
		t.Fatalf("banner does not name the goal:\n%s", got)
	}
	if !strings.Contains(got, "seed goal reached (time)") {
		t.Fatalf("stop line does not name the reason:\n%s", got)
	}
	if !strings.Contains(got, "ratio 0.00 of 0.00") && !strings.Contains(got, "ratio 0.00") {
		t.Fatalf("stop line has no ratio:\n%s", got)
	}
}

// seed -until-ratio 1 serves one full download, then stops itself
// without anyone interrupting it.
func TestSeedStopsItselfAtRatio(t *testing.T) {
	dir, src, man, data := seedGoalFixture(t)
	out := &syncBuffer{}
	done := runAsync([]string{"seed", "-addr", "127.0.0.1:0", "-until-ratio", "1",
		"-dir", filepath.Join(dir, "seed-pieces"), man, src}, out)
	addr := outputAddr(t, waitForOutput(t, out, "until ratio 1.00"))

	var getOut bytes.Buffer
	dest := filepath.Join(dir, "got.txt")
	if err := run([]string{"get", "-peer", addr, "-no-pex",
		"-dir", filepath.Join(dir, "get-pieces"), "-o", dest, man}, &getOut); err != nil {
		t.Fatalf("get: %v\n%s", err, getOut.String())
	}
	if got, err := os.ReadFile(dest); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("downloaded file mismatch: %v", err)
	}
	waitDone(t, done, out)
	if !strings.Contains(out.String(), "seed goal reached (ratio)") {
		t.Fatalf("seeder did not stop on ratio:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "ratio 1.00 of 1.00") {
		t.Fatalf("seeder stop line ratio wrong:\n%s", out.String())
	}
}

// get -seed-after: the first leecher finishes, keeps serving, the
// second leecher downloads from it alone, and the first stops
// itself once it has uploaded half the content.
func TestGetSeedAfterServesNextLeecherUntilRatio(t *testing.T) {
	dir, src, man, data := seedGoalFixture(t)
	_, seedAddr, cancel := startSeeder(t, dir, src, man)
	defer cancel()

	out := &syncBuffer{}
	dest := filepath.Join(dir, "got.txt")
	done := runAsync([]string{"get", "-peer", seedAddr, "-no-pex",
		"-seed-after", "-until-ratio", "0.5", "-listen", "127.0.0.1:0",
		"-dir", filepath.Join(dir, "pieces"), "-o", dest, man}, out)
	addr := outputAddr(t, waitForOutput(t, out, "listening on"))
	waitForOutput(t, out, "seeding hello.txt")
	if got, err := os.ReadFile(dest); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("first download mismatch: %v", err)
	}

	var out2 bytes.Buffer
	dest2 := filepath.Join(dir, "got2.txt")
	if err := run([]string{"get", "-peer", addr, "-no-pex",
		"-dir", filepath.Join(dir, "pieces2"), "-o", dest2, man}, &out2); err != nil {
		t.Fatalf("second get: %v\n%s", err, out2.String())
	}
	if got, err := os.ReadFile(dest2); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("second download mismatch: %v", err)
	}
	waitDone(t, done, out)
	got := out.String()
	if !strings.Contains(got, "done:") || !strings.Contains(got, "seed goal reached (ratio)") {
		t.Fatalf("seed-after output incomplete:\n%s", got)
	}
	// The ratio fired halfway through the second download; the
	// drain let that leecher finish instead of cutting it, which
	// is why its copy above is complete and the final ratio is
	// the full content, not the 0.50 goal.
	if !strings.Contains(got, "letting 1 interested peer(s) finish") {
		t.Fatalf("seed-after did not drain the interested peer:\n%s", got)
	}
	if !strings.Contains(got, "ratio 1.00 of 0.50") {
		t.Fatalf("seed-after final ratio wrong:\n%s", got)
	}
}

// get -seed-after on an already-complete store needs no peers: it
// assembles from the store and seeds for the goal duration.
func TestGetSeedAfterAlreadyHeldSeedsForSeedTime(t *testing.T) {
	dir, src, man, _ := seedGoalFixture(t)
	_, seedAddr, cancel := startSeeder(t, dir, src, man)
	defer cancel()

	pieces := filepath.Join(dir, "pieces")
	var out bytes.Buffer
	dest := filepath.Join(dir, "got.txt")
	if err := run([]string{"get", "-peer", seedAddr, "-dir", pieces, "-o", dest, man}, &out); err != nil {
		t.Fatalf("first get: %v\n%s", err, out.String())
	}

	seedOut := &syncBuffer{}
	done := runAsync([]string{"get", "-seed-after", "-seed-time", "300ms",
		"-listen", "127.0.0.1:0", "-dir", pieces, "-o", dest, man}, seedOut)
	waitDone(t, done, seedOut)
	got := seedOut.String()
	if !strings.Contains(got, "listening on") || !strings.Contains(got, "for seeding") {
		t.Fatalf("held seed-after did not listen for seeding:\n%s", got)
	}
	if !strings.Contains(got, "seed goal reached (time)") {
		t.Fatalf("held seed-after did not stop on time:\n%s", got)
	}
}

// Goal flags are validated before any work, and in get they are
// meaningless without the seeding phase they stop.
func TestSeedGoalFlagsRejected(t *testing.T) {
	_, src, man, _ := seedGoalFixture(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"seed", "-until-ratio", "-1", man, src}, "-until-ratio"},
		{[]string{"seed", "-until-ratio", "NaN", man, src}, "-until-ratio"},
		{[]string{"seed", "-seed-time", "-5s", man, src}, "-seed-time"},
		{[]string{"get", "-until-ratio", "2", man}, "-seed-after"},
		{[]string{"get", "-seed-time", "5m", man}, "-seed-after"},
		{[]string{"get", "-seed-after", "-until-ratio", "-0.5", man}, "-until-ratio"},
	} {
		var out bytes.Buffer
		err := run(tc.args, &out)
		if err == nil {
			t.Fatalf("args %v accepted", tc.args)
		}
		if !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("args %v: error %q does not name %s", tc.args, err, tc.want)
		}
	}
}
