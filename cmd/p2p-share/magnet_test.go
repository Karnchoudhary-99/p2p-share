package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Karnchoudhary-99/p2p-share/internal/magnet"
	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
)

func TestMagnetCommandPrintsParseableLink(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "hello.txt")
	os.WriteFile(src, bytes.Repeat([]byte("magnet!"), 40), 0o644)
	man := filepath.Join(dir, "hello.manifest.json")
	var out bytes.Buffer
	if err := run([]string{"manifest", "-piece-size", "64", "-o", man, src}, &out); err != nil {
		t.Fatal(err)
	}
	// manifest and show both surface the bare link.
	if !strings.Contains(out.String(), "magnet: magnet:?") {
		t.Fatalf("manifest output has no magnet link: %q", out.String())
	}
	out.Reset()
	if err := run([]string{"show", man}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "magnet: magnet:?") {
		t.Fatalf("show output has no magnet link: %q", out.String())
	}

	out.Reset()
	if err := run([]string{"magnet", "-tracker", "http://127.0.0.1:6969",
		"-peer", "127.0.0.1:6881", man}, &out); err != nil {
		t.Fatal(err)
	}
	link, err := magnet.Parse(strings.TrimSpace(out.String()))
	if err != nil {
		t.Fatalf("magnet command output does not parse: %v (%q)", err, out.String())
	}
	m, err := manifest.Load(man)
	if err != nil {
		t.Fatal(err)
	}
	if link.RootHash != m.RootHash || link.Name != "hello.txt" ||
		len(link.Trackers) != 1 || len(link.Peers) != 1 {
		t.Fatalf("link = %+v, manifest root %s", link, m.RootHash)
	}

	// Bad hints and bad usage fail loudly.
	for _, args := range [][]string{
		{"magnet"},
		{"magnet", "-peer", "no-port", man},
		{"magnet", "-tracker", "ftp://x", man},
		{"magnet", filepath.Join(dir, "missing.json")},
	} {
		if err := run(args, &out); err == nil {
			t.Errorf("run %v succeeded, want error", args)
		}
	}
}
