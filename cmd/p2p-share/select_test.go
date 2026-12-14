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

func TestGetOnlyDownloadsSelectedFiles(t *testing.T) {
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
	// show lists piece ranges so users can see what -only fetches.
	out.Reset()
	if err := run([]string{"show", man}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "empty.txt (0 bytes, no pieces)") ||
		!strings.Contains(out.String(), "disc2/b.bin (300 bytes, pieces ") {
		t.Fatalf("show output %q", out.String())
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

	dest := filepath.Join(dir, "partial-album")
	out.Reset()
	err = run([]string{"get", "-peer", ln.Addr().String(),
		"-only", "disc2", "-only", "empty.txt",
		"-dir", filepath.Join(dir, "get-pieces"), "-o", dest, man}, &out)
	if err != nil {
		t.Fatalf("get -only: %v (output %q)", err, out.String())
	}
	if !strings.Contains(out.String(), "selected 2 of 4 files") ||
		!strings.Contains(out.String(), "done: "+dest+" (2 of 4 files, 300 bytes") {
		t.Fatalf("get output %q", out.String())
	}
	got, err := os.ReadFile(filepath.Join(dest, "disc2", "b.bin"))
	if err != nil || !bytes.Equal(got, files["disc2/b.bin"]) {
		t.Fatalf("disc2/b.bin differs: %v", err)
	}
	if info, err := os.Stat(filepath.Join(dest, "empty.txt")); err != nil || info.Size() != 0 {
		t.Fatalf("empty.txt: %v %v", info, err)
	}
	for _, rel := range []string{"notes.txt", filepath.Join("disc1", "a.bin")} {
		if _, err := os.Stat(filepath.Join(dest, rel)); !os.IsNotExist(err) {
			t.Errorf("unselected %s exists (err %v)", rel, err)
		}
	}

	// Unknown -only fails before any download, naming the path.
	out.Reset()
	err = run([]string{"get", "-only", "disc3", "-dir", filepath.Join(dir, "p2"),
		"-o", filepath.Join(dir, "x"), man}, &out)
	if err == nil || !strings.Contains(err.Error(), `"disc3"`) {
		t.Fatalf("unknown -only err = %v", err)
	}

	// Selecting only an empty file needs no peers at all.
	destEmpty := filepath.Join(dir, "empty-only")
	out.Reset()
	if err := run([]string{"get", "-only", "empty.txt",
		"-dir", filepath.Join(dir, "p3"), "-o", destEmpty, man}, &out); err != nil {
		t.Fatalf("get -only empty.txt with no peers: %v (output %q)", err, out.String())
	}
	if _, err := os.Stat(filepath.Join(destEmpty, "empty.txt")); err != nil {
		t.Fatal(err)
	}
}

func TestGetOnlyRejectsSingleFileManifest(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "hello.txt")
	os.WriteFile(src, []byte("hello"), 0o644)
	man := filepath.Join(dir, "hello.manifest.json")
	var out bytes.Buffer
	if err := run([]string{"manifest", "-o", man, src}, &out); err != nil {
		t.Fatal(err)
	}
	err := run([]string{"get", "-only", "hello.txt", "-dir", filepath.Join(dir, "p"),
		"-o", filepath.Join(dir, "out.txt"), man}, &out)
	if err == nil || !strings.Contains(err.Error(), "single file") {
		t.Fatalf("err = %v, want single-file rejection", err)
	}
}
