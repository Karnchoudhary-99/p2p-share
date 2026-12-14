package main

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Karnchoudhary-99/p2p-share/internal/dht"
	"github.com/Karnchoudhary-99/p2p-share/internal/magnet"
	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
	"github.com/Karnchoudhary-99/p2p-share/internal/store"
	"github.com/Karnchoudhary-99/p2p-share/internal/swarm"
)

// dhtFixture seeds a file and announces it to a bootstrap DHT
// node, returning everything a leecher needs to find it with
// nothing but the bootstrap address.
func dhtFixture(t *testing.T) (dir string, data []byte, man string, m *manifest.Manifest, bootstrap *dht.Node) {
	t.Helper()
	dir = t.TempDir()
	data = bytes.Repeat([]byte("trackerless!"), 300)
	src := filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatal(err)
	}
	man = filepath.Join(dir, "hello.manifest.json")
	var out bytes.Buffer
	if err := run([]string{"manifest", "-piece-size", "128", "-o", man, src}, &out); err != nil {
		t.Fatal(err)
	}
	var err error
	m, err = manifest.Load(man)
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
	t.Cleanup(cancel)
	go func() { _ = seeder.Serve(ctx, ln) }()

	bootstrap, err = dht.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bootstrap.Close() })

	// The seeder's own DHT node announces its TCP port, exactly
	// as `seed -dht <bootstrap>` does.
	seederDHT, err := dht.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { seederDHT.Close() })
	if err := seederDHT.Bootstrap(ctx, []string{bootstrap.Addr()}); err != nil {
		t.Fatal(err)
	}
	root, err := dht.ParseID(m.RootHash)
	if err != nil {
		t.Fatal(err)
	}
	_, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	tcpPort, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := seederDHT.Announce(ctx, root, tcpPort); err != nil {
		t.Fatal(err)
	}
	return dir, data, man, m, bootstrap
}

func TestGetDiscoversSeederViaDHT(t *testing.T) {
	dir, data, man, _, bootstrap := dhtFixture(t)
	dest := filepath.Join(dir, "downloaded.txt")
	var out bytes.Buffer
	// No -peer, no -tracker: the DHT bootstrap is the only way in.
	if err := run([]string{"get", "-dht", bootstrap.Addr(),
		"-dir", filepath.Join(dir, "get-pieces"), "-o", dest, man}, &out); err != nil {
		t.Fatalf("get via dht: %v (output %q)", err, out.String())
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("downloaded file differs: %v", err)
	}
	if !strings.Contains(out.String(), "dht returned 1 peer(s)") {
		t.Fatalf("get output %q", out.String())
	}
}

func TestGetMagnetDiscoversSeederViaDHT(t *testing.T) {
	dir, data, _, m, bootstrap := dhtFixture(t)
	link, err := magnet.FromManifest(m, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "downloaded.txt")
	var out bytes.Buffer
	// A bare magnet link (no peer/tracker hints) plus a DHT
	// bootstrap: peers, manifest and pieces all come from the DHT
	// path.
	if err := run([]string{"get", "-dht", bootstrap.Addr(),
		"-dir", filepath.Join(dir, "get-pieces"), "-o", dest, link.String()}, &out); err != nil {
		t.Fatalf("get magnet via dht: %v (output %q)", err, out.String())
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("downloaded file differs: %v", err)
	}
	if !strings.Contains(out.String(), "dht returned 1 peer(s)") {
		t.Fatalf("get output %q", out.String())
	}
}
