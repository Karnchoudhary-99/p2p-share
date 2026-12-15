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

func TestDHTCommandRejectsBadFlags(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"dht", "-refresh", "-1s"}, &out); err == nil ||
		!strings.Contains(err.Error(), "-refresh") {
		t.Fatalf("negative refresh error = %v", err)
	}
	if err := run([]string{"dht", "extra"}, &out); err == nil ||
		!strings.Contains(err.Error(), "usage:") {
		t.Fatalf("extra arg error = %v", err)
	}
}

func TestLoadSaveKnownNodesHelpers(t *testing.T) {
	node, err := dht.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()
	dir := t.TempDir()
	known := filepath.Join(dir, "known.json")
	var out bytes.Buffer
	// Missing file: first run, no addresses, no failure.
	if addrs := loadKnownNodes(&out, node, known); len(addrs) != 0 {
		t.Fatalf("missing file addrs = %v", addrs)
	}
	if !strings.Contains(out.String(), "not found yet") {
		t.Fatalf("missing file output %q", out.String())
	}
	// Broken file: reported and ignored.
	if err := os.WriteFile(known, []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if addrs := loadKnownNodes(&out, node, known); len(addrs) != 0 ||
		!strings.Contains(out.String(), "ignored") {
		t.Fatalf("broken file: addrs %v output %q", addrs, out.String())
	}
	// Save then load into a fresh node returns the addresses.
	peer, err := dht.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	node.Routing().Add(dht.Contact{ID: peer.ID(), Addr: peer.Addr()})
	saveKnownNodes(&out, node, known)
	fresh, err := dht.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	out.Reset()
	addrs := loadKnownNodes(&out, fresh, known)
	if len(addrs) != 1 || addrs[0] != peer.Addr() {
		t.Fatalf("loaded addrs = %v, want [%s]", addrs, peer.Addr())
	}
	if !strings.Contains(out.String(), "loaded 1 known DHT node") {
		t.Fatalf("load output %q", out.String())
	}
}

// A leecher with only a known-nodes file from an earlier run —
// no -dht bootstrap address at all — still finds the swarm, and
// the file is updated with the nodes this run met.
func TestGetDiscoversSeederViaKnownNodesOnly(t *testing.T) {
	dir, data, man, _, bootstrap := dhtFixture(t)
	known := filepath.Join(dir, "known.json")
	if err := dht.SaveContacts(known, []dht.Contact{
		{ID: bootstrap.ID(), Addr: bootstrap.Addr()},
	}); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "downloaded.txt")
	var out bytes.Buffer
	if err := run([]string{"get", "-dht-known", known,
		"-dir", filepath.Join(dir, "get-pieces"), "-o", dest, man}, &out); err != nil {
		t.Fatalf("get via known nodes: %v (output %q)", err, out.String())
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("downloaded file differs: %v", err)
	}
	if !strings.Contains(out.String(), "loaded 1 known DHT node") ||
		!strings.Contains(out.String(), "dht returned 1 peer(s)") {
		t.Fatalf("get output %q", out.String())
	}
	saved, err := dht.LoadContacts(known)
	if err != nil || len(saved) == 0 {
		t.Fatalf("known file after get: %v, %v", saved, err)
	}
	found := false
	for _, c := range saved {
		if c.ID == bootstrap.ID() {
			found = true
		}
	}
	if !found {
		t.Fatalf("bootstrap node not saved back: %v", saved)
	}
}

func TestSeedDHTKnownWithoutNodesExplainsItself(t *testing.T) {
	var out bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	known := filepath.Join(t.TempDir(), "known.json")
	finish := startDHTAnnouncing(ctx, &out, "127.0.0.1:0", nil, known,
		strings.Repeat("ab", 32), 6881)
	cancel() // as Ctrl-C does before finishAnnounce in cmdSeed
	finish()
	if !strings.Contains(out.String(), "no bootstrap nodes and no known nodes") {
		t.Fatalf("output %q", out.String())
	}
	// Finishing still saves the (empty) table, so the file the
	// message points at now exists for next time.
	if _, err := dht.LoadContacts(known); err != nil {
		t.Fatalf("known file after finish: %v", err)
	}
}
