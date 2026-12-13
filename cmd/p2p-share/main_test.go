package main

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
	"github.com/Karnchoudhary-99/p2p-share/internal/store"
	"github.com/Karnchoudhary-99/p2p-share/internal/swarm"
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

func TestGetDownloadsFromSeederAndResumes(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("peer-to-peer!"), 200) // 2600 bytes
	src := filepath.Join(dir, "hello.txt")
	os.WriteFile(src, data, 0o644)
	man := filepath.Join(dir, "hello.manifest.json")
	var out bytes.Buffer
	if err := run([]string{"manifest", "-piece-size", "128", "-o", man, src}, &out); err != nil {
		t.Fatal(err)
	}

	// A seeder node on localhost, as `seed` would run it.
	m, err := manifest.Load(man)
	if err != nil {
		t.Fatal(err)
	}
	seedStore, err := store.Open(filepath.Join(dir, "seed-pieces"), m)
	if err != nil {
		t.Fatal(err)
	}
	if err := seedStore.ImportFile(src); err != nil {
		t.Fatal(err)
	}
	seeder, err := swarm.New(m, seedStore)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = seeder.Serve(ctx, ln) }()

	// get with no peer and an empty store must fail, not hang.
	getDir := filepath.Join(dir, "get-pieces")
	dest := filepath.Join(dir, "downloaded.txt")
	out.Reset()
	if err := run([]string{"get", "-dir", getDir, "-o", dest, man}, &out); err == nil {
		t.Fatal("get without a peer succeeded on an empty store")
	}

	out.Reset()
	if err := run([]string{"get", "-peer", ln.Addr().String(), "-dir", getDir, "-o", dest, man}, &out); err != nil {
		t.Fatalf("get: %v (output %q)", err, out.String())
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("downloaded file differs: %v", err)
	}
	if !strings.Contains(out.String(), "done:") {
		t.Fatalf("get output %q", out.String())
	}

	// Resume: store is complete, so get needs no peer at all.
	dest2 := filepath.Join(dir, "again.txt")
	out.Reset()
	if err := run([]string{"get", "-dir", getDir, "-o", dest2, man}, &out); err != nil {
		t.Fatalf("resume get: %v", err)
	}
	got, _ = os.ReadFile(dest2)
	if !bytes.Equal(got, data) {
		t.Fatal("resumed file differs")
	}
}

func TestSeedRejectsFileThatDoesNotMatchManifest(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "a.txt")
	os.WriteFile(src, bytes.Repeat([]byte("a"), 500), 0o644)
	man := filepath.Join(dir, "a.manifest.json")
	var out bytes.Buffer
	if err := run([]string{"manifest", "-piece-size", "64", "-o", man, src}, &out); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(dir, "b.txt")
	os.WriteFile(other, bytes.Repeat([]byte("b"), 500), 0o644)
	// Import verification runs before listening, so this returns
	// instead of blocking as a seeder.
	if err := run([]string{"seed", "-dir", filepath.Join(dir, "pieces"), man, other}, &out); err == nil {
		t.Fatal("seed accepted a file that does not match the manifest")
	}
}

func TestHumanBytes(t *testing.T) {
	for n, want := range map[int64]string{
		0: "0 B", 512: "512 B", 1023: "1023 B",
		1024: "1.0 KiB", 1536: "1.5 KiB",
		300000: "293.0 KiB", 5 << 20: "5.0 MiB", 3 << 30: "3.0 GiB",
	} {
		if got := humanBytes(n); got != want {
			t.Errorf("humanBytes(%d) = %q, want %q", n, got, want)
		}
	}
}
