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

	"github.com/Karnchoudhary-99/p2p-share/internal/magnet"
	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
	"github.com/Karnchoudhary-99/p2p-share/internal/store"
	"github.com/Karnchoudhary-99/p2p-share/internal/swarm"
	"github.com/Karnchoudhary-99/p2p-share/internal/tracker"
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

// startSeeder serves src's manifest from a localhost node, as `seed`
// would, and returns the manifest and listen address.
func startSeeder(t *testing.T, dir, src, man string) (*manifest.Manifest, string, context.CancelFunc) {
	t.Helper()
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
	go func() { _ = seeder.Serve(ctx, ln) }()
	return m, ln.Addr().String(), cancel
}

func TestGetFromMagnetLinkOnly(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("magnet-download!"), 200)
	src := filepath.Join(dir, "hello.txt")
	os.WriteFile(src, data, 0o644)
	man := filepath.Join(dir, "hello.manifest.json")
	var out bytes.Buffer
	if err := run([]string{"manifest", "-piece-size", "128", "-o", man, src}, &out); err != nil {
		t.Fatal(err)
	}
	m, addr, stop := startSeeder(t, dir, src, man)

	// The link is all the leecher gets: no manifest file, no flags.
	link, err := magnet.FromManifest(m, nil, []string{addr})
	if err != nil {
		t.Fatal(err)
	}
	getDir := filepath.Join(dir, "get-pieces")
	dest := filepath.Join(dir, "downloaded.txt")
	out.Reset()
	if err := run([]string{"get", "-dir", getDir, "-o", dest, link.String()}, &out); err != nil {
		t.Fatalf("get via magnet: %v (output %q)", err, out.String())
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("downloaded file differs: %v", err)
	}
	if !strings.Contains(out.String(), "manifest fetched:") {
		t.Fatalf("get output %q", out.String())
	}

	// Seeder gone, bare link (no hints): the cached manifest plus
	// the complete store must still assemble offline.
	stop()
	bare, err := magnet.FromManifest(m, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	dest2 := filepath.Join(dir, "again.txt")
	out.Reset()
	if err := run([]string{"get", "-dir", getDir, "-o", dest2, bare.String()}, &out); err != nil {
		t.Fatalf("offline magnet resume: %v (output %q)", err, out.String())
	}
	got, err = os.ReadFile(dest2)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("resumed file differs: %v", err)
	}
	if !strings.Contains(out.String(), "using cached manifest") {
		t.Fatalf("resume output %q", out.String())
	}

	// A bare link with no cache and no hints fails fast, not hangs.
	out.Reset()
	if err := run([]string{"get", "-dir", filepath.Join(dir, "empty"),
		"-o", filepath.Join(dir, "nope.txt"), bare.String()}, &out); err == nil {
		t.Fatal("bare magnet with no peers/cache succeeded")
	}
}

func TestGetFromMagnetTrackerHintOnly(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("tracker-magnet!"), 200)
	src := filepath.Join(dir, "hello.txt")
	os.WriteFile(src, data, 0o644)
	man := filepath.Join(dir, "hello.manifest.json")
	var out bytes.Buffer
	if err := run([]string{"manifest", "-piece-size", "128", "-o", man, src}, &out); err != nil {
		t.Fatal(err)
	}
	m, addr, stop := startSeeder(t, dir, src, man)
	defer stop()

	trackerSrv := httptest.NewServer(tracker.Handler(tracker.NewRegistry(0, 0)))
	defer trackerSrv.Close()
	client, err := tracker.NewClient(trackerSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Announce(context.Background(), tracker.Announce{
		RootHash: m.RootHash, Addr: addr,
		Event: tracker.EventStarted, Complete: true,
	}); err != nil {
		t.Fatal(err)
	}

	// Only a tracker hint in the link: discovery must supply the
	// peer for both the manifest fetch and the download.
	link, err := magnet.FromManifest(m, []string{trackerSrv.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "downloaded.txt")
	out.Reset()
	if err := run([]string{"get", "-dir", filepath.Join(dir, "get-pieces"),
		"-o", dest, link.String()}, &out); err != nil {
		t.Fatalf("get via tracker magnet: %v (output %q)", err, out.String())
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("downloaded file differs: %v", err)
	}
}
