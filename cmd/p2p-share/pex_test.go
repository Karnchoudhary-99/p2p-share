package main

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
	"github.com/Karnchoudhary-99/p2p-share/internal/store"
	"github.com/Karnchoudhary-99/p2p-share/internal/swarm"
)

// A CLI get given only one of two complementary peers completes by
// discovering the second through peer exchange, and says so.
func TestGetDiscoversPeerViaPeerExchange(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("peer-exchange!"), 200)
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

	// Two nodes holding complementary halves, introduced to each
	// other by an outbound Connect (what seed -peer does).
	serveHalf := func(name string, keep func(int) bool) (*swarm.Node, string) {
		st, err := store.Open(filepath.Join(dir, name), m)
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range m.Pieces {
			if keep(p.Index) {
				if err := st.Put(p.Index, data[p.Offset:p.Offset+p.Length]); err != nil {
					t.Fatal(err)
				}
			}
		}
		node, err := swarm.New(m, st)
		if err != nil {
			t.Fatal(err)
		}
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		go func() { _ = node.Serve(ctx, ln) }()
		addr := ln.Addr().String()
		if err := node.ConfigureAdvertiseAddr(addr); err != nil {
			t.Fatal(err)
		}
		return node, addr
	}
	evens, evensAddr := serveHalf("evens", func(i int) bool { return i%2 == 0 })
	odds, oddsAddr := serveHalf("odds", func(i int) bool { return i%2 == 1 })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = odds.Connect(ctx, evensAddr) }()
	deadline := time.Now().Add(5 * time.Second)
	for len(evens.KnownPeers()) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("evens never learned odds via peer exchange")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if evens.KnownPeers()[0] != oddsAddr {
		t.Fatalf("evens knows %v, want [%s]", evens.KnownPeers(), oddsAddr)
	}

	out.Reset()
	dest := filepath.Join(dir, "got.txt")
	err = run([]string{"get", "-peer", evensAddr,
		"-dir", filepath.Join(dir, "pieces"), "-o", dest, man}, &out)
	if err != nil {
		t.Fatalf("get via peer exchange: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "peer exchange: learned") ||
		!strings.Contains(out.String(), "dialed 1") {
		t.Fatalf("output does not report peer exchange:\n%s", out.String())
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("downloaded file mismatch: %v", err)
	}
}

func TestGetRejectsBadMaxPeers(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "hello.txt")
	os.WriteFile(src, []byte("hello"), 0o644)
	man := filepath.Join(dir, "hello.manifest.json")
	var out bytes.Buffer
	if err := run([]string{"manifest", "-o", man, src}, &out); err != nil {
		t.Fatal(err)
	}
	err := run([]string{"get", "-max-peers", "-1", man}, &out)
	if err == nil || !strings.Contains(err.Error(), "-max-peers") {
		t.Fatalf("bad -max-peers err = %v", err)
	}
}
