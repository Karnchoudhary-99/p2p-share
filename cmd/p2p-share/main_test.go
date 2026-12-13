package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManifestShowVerifyFlow(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "hello.txt")
	os.WriteFile(file, bytes.Repeat([]byte("hello p2p\n"), 100), 0o644)
	man := filepath.Join(dir, "hello.manifest.json")
	var out bytes.Buffer
	if err := run([]string{"manifest", "-piece-size", "64", "-o", man, file}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "pieces of 64") {
		t.Fatalf("manifest output %q", out.String())
	}
	out.Reset()
	if err := run([]string{"show", man}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "name: hello.txt") {
		t.Fatalf("show output %q", out.String())
	}
	out.Reset()
	if err := run([]string{"verify", man, file}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "ok:") {
		t.Fatalf("verify output %q", out.String())
	}
	// Corrupt one byte: verify must fail.
	raw, _ := os.ReadFile(file)
	raw[10] ^= 0xff
	os.WriteFile(file, raw, 0o644)
	if err := run([]string{"verify", man, file}, &out); err == nil {
		t.Fatal("corrupt file verified")
	}
}

func TestRunRejectsBadUsage(t *testing.T) {
	var out bytes.Buffer
	for _, args := range [][]string{nil, {"nope"}, {"show"}, {"verify", "only-one"}} {
		if err := run(args, &out); err == nil {
			t.Fatalf("args %v accepted", args)
		}
	}
}
