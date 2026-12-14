package main

import (
	"bytes"
	"context"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
	"github.com/Karnchoudhary-99/p2p-share/internal/store"
	"github.com/Karnchoudhary-99/p2p-share/internal/swarm"
	"github.com/Karnchoudhary-99/p2p-share/internal/tracker"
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
	if err := run([]string{"get", "-peer", ln.Addr().String(), "-request-timeout", "5s", "-no-endgame", "-dir", getDir, "-o", dest, man}, &out); err != nil {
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

func TestGetDiscoversSeederViaTracker(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("discover-me!"), 300)
	src := filepath.Join(dir, "hello.txt")
	os.WriteFile(src, data, 0o644)
	man := filepath.Join(dir, "hello.manifest.json")
	var out bytes.Buffer
	if err := run([]string{"manifest", "-piece-size", "128", "-o", man, src}, &out); err != nil {
		t.Fatal(err)
	}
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

	trackerSrv := httptest.NewServer(tracker.Handler(tracker.NewRegistry(0, 0)))
	defer trackerSrv.Close()
	client, err := tracker.NewClient(trackerSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Announce(context.Background(), tracker.Announce{
		RootHash: m.RootHash, Addr: ln.Addr().String(),
		Event: tracker.EventStarted, Complete: true,
	}); err != nil {
		t.Fatal(err)
	}

	// No -peer at all: the tracker is the only source of peers.
	dest := filepath.Join(dir, "downloaded.txt")
	out.Reset()
	if err := run([]string{"get", "-tracker", trackerSrv.URL,
		"-dir", filepath.Join(dir, "get-pieces"), "-o", dest, man}, &out); err != nil {
		t.Fatalf("get via tracker: %v (output %q)", err, out.String())
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("downloaded file differs: %v", err)
	}
	if !strings.Contains(out.String(), "tracker returned 1 peer(s)") {
		t.Fatalf("get output %q", out.String())
	}
}

func TestGetFallsBackToPeerWhenTrackerDown(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("fallback!"), 200)
	src := filepath.Join(dir, "hello.txt")
	os.WriteFile(src, data, 0o644)
	man := filepath.Join(dir, "hello.manifest.json")
	var out bytes.Buffer
	if err := run([]string{"manifest", "-piece-size", "128", "-o", man, src}, &out); err != nil {
		t.Fatal(err)
	}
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

	dest := filepath.Join(dir, "downloaded.txt")
	out.Reset()
	// Port 1 on loopback refuses immediately: discovery fails, the
	// explicit -peer must still carry the download.
	if err := run([]string{"get", "-tracker", "http://127.0.0.1:1",
		"-peer", ln.Addr().String(),
		"-dir", filepath.Join(dir, "get-pieces"), "-o", dest, man}, &out); err != nil {
		t.Fatalf("get with dead tracker: %v (output %q)", err, out.String())
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("downloaded file differs: %v", err)
	}
	if !strings.Contains(out.String(), "tracker discovery failed") {
		t.Fatalf("get output %q", out.String())
	}
}

func TestMergePeersAndAnnounceAddr(t *testing.T) {
	merged := mergePeers(
		[]string{"127.0.0.1:1", "127.0.0.1:2"},
		[]string{"127.0.0.1:2", "127.0.0.1:3", ""},
	)
	want := []string{"127.0.0.1:1", "127.0.0.1:2", "127.0.0.1:3"}
	if len(merged) != len(want) {
		t.Fatalf("merged = %v, want %v", merged, want)
	}
	for i := range want {
		if merged[i] != want[i] {
			t.Fatalf("merged = %v, want %v", merged, want)
		}
	}

	wildcard := &net.TCPAddr{IP: net.IPv4zero, Port: 6881}
	addr, err := resolveAnnounceAddr(wildcard, "")
	if err != nil || addr != "127.0.0.1:6881" {
		t.Fatalf("wildcard announce = %q, %v", addr, err)
	}
	addr, err = resolveAnnounceAddr(wildcard, "example.com:7000")
	if err != nil || addr != "example.com:7000" {
		t.Fatalf("override announce = %q, %v", addr, err)
	}
	if _, err := resolveAnnounceAddr(wildcard, "no-port"); err == nil {
		t.Fatal("invalid -announce accepted")
	}
}

func TestTrackerRejectsIntervalAboveTTL(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"tracker", "-ttl", "10s", "-interval", "30s"}, &out); err == nil {
		t.Fatal("tracker accepted interval >= ttl")
	}
}

func TestMultiFileManifestSeedGetFlow(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "album")
	files := map[string][]byte{
		"notes.txt":   bytes.Repeat([]byte("liner notes\n"), 40),
		"disc1/a.bin": bytes.Repeat([]byte{1, 2, 3, 4}, 200),
		"disc2/b.bin": bytes.Repeat([]byte{9, 9}, 150),
		"empty.txt":   {},
	}
	for rel, data := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	man := filepath.Join(dir, "album.manifest.json")
	var out bytes.Buffer
	if err := run([]string{"manifest", "-piece-size", "128", "-o", man, root}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "4 files") {
		t.Fatalf("manifest output %q", out.String())
	}
	out.Reset()
	if err := run([]string{"show", man}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "files: 4") || !strings.Contains(out.String(), "disc1/a.bin") {
		t.Fatalf("show output %q", out.String())
	}
	out.Reset()
	if err := run([]string{"verify", man, root}, &out); err != nil {
		t.Fatalf("verify tree: %v", err)
	}

	m, err := manifest.Load(man)
	if err != nil {
		t.Fatal(err)
	}
	seedStore, err := store.Open(filepath.Join(dir, "seed-pieces"), m)
	if err != nil {
		t.Fatal(err)
	}
	if err := seedStore.ImportPath(root); err != nil {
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

	dest := filepath.Join(dir, "downloaded-album")
	out.Reset()
	if err := run([]string{"get", "-peer", ln.Addr().String(), "-dir", filepath.Join(dir, "get-pieces"), "-o", dest, man}, &out); err != nil {
		t.Fatalf("get tree: %v (output %q)", err, out.String())
	}
	if !strings.Contains(out.String(), "4 files") {
		t.Fatalf("get output %q", out.String())
	}
	for rel, want := range files {
		got, err := os.ReadFile(filepath.Join(dest, filepath.FromSlash(rel)))
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s differs: %v", rel, err)
		}
	}
	// One flipped byte in the source tree: verify must fail.
	p := filepath.Join(root, "disc2", "b.bin")
	raw, _ := os.ReadFile(p)
	raw[0] ^= 0xff
	os.WriteFile(p, raw, 0o644)
	if err := run([]string{"verify", man, root}, &out); err == nil {
		t.Fatal("corrupt tree verified")
	}
	// Seeding a tree that does not match fails before listening.
	if err := run([]string{"seed", "-dir", filepath.Join(dir, "bad-pieces"), man, root}, &out); err == nil {
		t.Fatal("seed accepted a corrupt tree")
	}
}
