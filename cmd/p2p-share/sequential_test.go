package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// get -sequential completes byte-identically and says which order it
// used; a plain get reports the rarest-first default.
func TestGetSequentialAndDefaultOrder(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("in-order-please!"), 20000) // 320000 bytes
	src := filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatal(err)
	}
	man := filepath.Join(dir, "hello.manifest.json")
	var out bytes.Buffer
	if err := run([]string{"manifest", "-piece-size", "65536", "-o", man, src}, &out); err != nil {
		t.Fatal(err)
	}
	_, addr, cancel := startSeeder(t, dir, src, man)
	defer cancel()

	out.Reset()
	dest := filepath.Join(dir, "got.txt")
	err := run([]string{"get", "-peer", addr, "-sequential",
		"-dir", filepath.Join(dir, "pieces"), "-o", dest, man}, &out)
	if err != nil {
		t.Fatalf("sequential get: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "sequential order") {
		t.Fatalf("output does not report sequential order:\n%s", out.String())
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("sequential file mismatch: %v", err)
	}

	out.Reset()
	dest2 := filepath.Join(dir, "got2.txt")
	err = run([]string{"get", "-peer", addr,
		"-dir", filepath.Join(dir, "pieces2"), "-o", dest2, man}, &out)
	if err != nil {
		t.Fatalf("default get: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "rarest-first order") {
		t.Fatalf("output does not report rarest-first order:\n%s", out.String())
	}
	got, err = os.ReadFile(dest2)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("default file mismatch: %v", err)
	}
}
