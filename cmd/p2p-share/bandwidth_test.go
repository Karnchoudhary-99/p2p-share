package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseBandwidth(t *testing.T) {
	good := map[string]int64{
		"0":         0,
		"1048576":   1048576,
		"500KB":     500_000,
		"500kb/s":   500_000,
		"2MiB":      2 << 20,
		"1.5MiB":    3 << 19,
		" 256 KiB ": 256 << 10,
		"1GB":       1_000_000_000,
		"1GiB":      1 << 30,
		"512B":      512,
		"10MB/s":    10_000_000,
	}
	for in, want := range good {
		got, err := parseBandwidth(in)
		if err != nil || got != want {
			t.Errorf("parseBandwidth(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "fast", "-5KB", "5XB", "KB", "1e999GB", "NaN", "+Inf", "5 KB/s/s"} {
		if got, err := parseBandwidth(in); err == nil {
			t.Errorf("parseBandwidth(%q) = %d, want error", in, got)
		}
	}
}

// A capped get still completes, says so up front, and reports the
// pacing it did. 2600 bytes in 128-byte pieces at 2KiB/s: the burst
// covers 2048, the rest paces for roughly a quarter second.
func TestGetWithDownloadCap(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("peer-to-peer!"), 200)
	src := filepath.Join(dir, "hello.txt")
	os.WriteFile(src, data, 0o644)
	man := filepath.Join(dir, "hello.manifest.json")
	var out bytes.Buffer
	if err := run([]string{"manifest", "-piece-size", "128", "-o", man, src}, &out); err != nil {
		t.Fatal(err)
	}
	_, addr, cancel := startSeeder(t, dir, src, man)
	defer cancel()
	out.Reset()
	start := time.Now()
	dest := filepath.Join(dir, "got.txt")
	err := run([]string{"get", "-peer", addr, "-max-download", "2KiB",
		"-dir", filepath.Join(dir, "pieces"), "-o", dest, man}, &out)
	if err != nil {
		t.Fatalf("capped get: %v\n%s", err, out.String())
	}
	if elapsed := time.Since(start); elapsed < 150*time.Millisecond {
		t.Fatalf("capped get took %s, want visible pacing", elapsed)
	}
	if !strings.Contains(out.String(), "bandwidth caps:") ||
		!strings.Contains(out.String(), "paced") {
		t.Fatalf("output does not report caps:\n%s", out.String())
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("downloaded file mismatch: %v", err)
	}
}

func TestGetRejectsBadBandwidthFlag(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "hello.txt")
	os.WriteFile(src, []byte("hello"), 0o644)
	man := filepath.Join(dir, "hello.manifest.json")
	var out bytes.Buffer
	if err := run([]string{"manifest", "-o", man, src}, &out); err != nil {
		t.Fatal(err)
	}
	err := run([]string{"get", "-max-download", "veryfast", man}, &out)
	if err == nil || !strings.Contains(err.Error(), "-max-download") {
		t.Fatalf("bad cap err = %v, want -max-download error", err)
	}
}
