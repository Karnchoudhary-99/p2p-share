package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseBlockSize(t *testing.T) {
	good := map[string]int{
		"":       0, // default
		"16KiB":  16 << 10,
		"1KiB":   1 << 10,
		"128KiB": 128 << 10,
		"32768":  32768,
	}
	for in, want := range good {
		got, err := parseBlockSize(in)
		if err != nil || got != want {
			t.Errorf("parseBlockSize(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"512", "256KiB", "1MiB", "0", "-16KiB", "big"} {
		if got, err := parseBlockSize(in); err == nil {
			t.Errorf("parseBlockSize(%q) = %d, want error", in, got)
		}
	}
}

// A get with an explicit small block size completes and reports the
// blocks it received; -no-blocks reports none.
func TestGetWithBlockSizeAndNoBlocks(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("block-by-block!"), 20000) // 300000 bytes
	src := filepath.Join(dir, "hello.txt")
	os.WriteFile(src, data, 0o644)
	man := filepath.Join(dir, "hello.manifest.json")
	var out bytes.Buffer
	if err := run([]string{"manifest", "-piece-size", "262144", "-o", man, src}, &out); err != nil {
		t.Fatal(err)
	}
	_, addr, cancel := startSeeder(t, dir, src, man)
	defer cancel()

	out.Reset()
	dest := filepath.Join(dir, "got.txt")
	err := run([]string{"get", "-peer", addr, "-block-size", "16KiB",
		"-dir", filepath.Join(dir, "pieces"), "-o", dest, man}, &out)
	if err != nil {
		t.Fatalf("block get: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "blocks: 19 received") {
		t.Fatalf("output does not report blocks:\n%s", out.String())
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("downloaded file mismatch: %v", err)
	}

	out.Reset()
	dest2 := filepath.Join(dir, "got2.txt")
	err = run([]string{"get", "-peer", addr, "-no-blocks",
		"-dir", filepath.Join(dir, "pieces2"), "-o", dest2, man}, &out)
	if err != nil {
		t.Fatalf("no-blocks get: %v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "blocks:") {
		t.Fatalf("no-blocks output reports blocks:\n%s", out.String())
	}
	got, err = os.ReadFile(dest2)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("no-blocks file mismatch: %v", err)
	}
}

func TestGetRejectsBadBlockSize(t *testing.T) {
	var out bytes.Buffer
	err := run([]string{"get", "-block-size", "1MiB", "whatever.manifest.json"}, &out)
	if err == nil || !strings.Contains(err.Error(), "-block-size") {
		t.Fatalf("err = %v, want -block-size rejection", err)
	}
}
