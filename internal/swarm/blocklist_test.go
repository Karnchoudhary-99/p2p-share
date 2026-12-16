package swarm

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/blocklist"
)

func mustBlocklist(t *testing.T, text string) *blocklist.List {
	t.Helper()
	l, err := blocklist.Parse(strings.NewReader(text))
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestBlocklistedInboundRefusedBeforeHandshake(t *testing.T) {
	m, src := fixtureManifest(t, fixtureData(256), 64)
	node := fixtureNode(t, m, src, nil)
	node.ConfigureBlocklist(mustBlocklist(t, "127.0.0.0/8\n"))
	addr := serve(t, node)

	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := readSome(t, c); !errors.Is(err, io.EOF) {
		t.Fatalf("blocked connection read err = %v, want EOF (closed unhandshaken)", err)
	}
	s := node.Stats()
	if s.BlockedInbound != 1 || s.BlocklistEntries != 1 {
		t.Fatalf("stats BlockedInbound=%d entries=%d, want 1/1", s.BlockedInbound, s.BlocklistEntries)
	}
	// Refused before the slot reservation: blocked arrivals must
	// not consume inbound capacity.
	if live, _, _ := node.inbound.snapshot(); live != 0 {
		t.Fatalf("live inbound = %d, want 0 (blocked peer took a slot)", live)
	}
}

func TestAllowExceptionAdmitsInbound(t *testing.T) {
	m, src := fixtureManifest(t, fixtureData(256), 64)
	node := fixtureNode(t, m, src, nil)
	node.ConfigureBlocklist(mustBlocklist(t, "127.0.0.0/8\n!127.0.0.1\n"))
	addr := serve(t, node)

	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := readSome(t, c); err != nil {
		t.Fatalf("allow-excepted connection got no handshake bytes: %v", err)
	}
	if s := node.Stats(); s.BlockedInbound != 0 {
		t.Fatalf("BlockedInbound = %d, want 0", s.BlockedInbound)
	}
}

func TestConnectRefusesBlocklistedPeer(t *testing.T) {
	m, src := fixtureManifest(t, fixtureData(256), 64)
	seeder := fixtureNode(t, m, src, nil)
	addr := serve(t, seeder)

	leecher := fixtureNode(t, m, src, func(int) bool { return false })
	leecher.ConfigureBlocklist(mustBlocklist(t, "127.0.0.0/8\n::1\n"))

	// IP literal: refused before dialling.
	err := leecher.Connect(context.Background(), addr)
	if !errors.Is(err, ErrPeerBlocked) {
		t.Fatalf("Connect(blocked literal) err = %v, want ErrPeerBlocked", err)
	}
	// Hostname resolving into the blocked network: dialled, then
	// closed before the handshake.
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	err = leecher.Connect(context.Background(), net.JoinHostPort("localhost", port))
	if !errors.Is(err, ErrPeerBlocked) {
		t.Fatalf("Connect(localhost into blocked net) err = %v, want ErrPeerBlocked", err)
	}
	if s := leecher.Stats(); s.BlockedOutbound != 2 {
		t.Fatalf("BlockedOutbound = %d, want 2", s.BlockedOutbound)
	}
	if seeder.PeerCount() != 0 {
		t.Fatal("seeder holds a connection from a blocked peer")
	}
}

func TestDownloadSkipsBlocklistedPeer(t *testing.T) {
	m, src := fixtureManifest(t, fixtureData(256), 64)
	seeder := fixtureNode(t, m, src, nil)
	addr := serve(t, seeder)

	leecher := fixtureNode(t, m, src, func(int) bool { return false })
	leecher.ConfigureBlocklist(mustBlocklist(t, "127.0.0.0/8\n"))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := leecher.Download(ctx, []string{addr}, DownloadOptions{})
	if err == nil {
		t.Fatal("download from only a blocklisted peer succeeded")
	}
	if s := leecher.Stats(); s.BlockedOutbound != 1 {
		t.Fatalf("BlockedOutbound = %d, want 1", s.BlockedOutbound)
	}
	if leecher.Store().Complete() {
		t.Fatal("store complete after a refused download")
	}
}

func TestFetchManifestSkipsBlocklistedPeer(t *testing.T) {
	m, src := fixtureManifest(t, fixtureData(256), 64)
	seeder := fixtureNode(t, m, src, nil)
	addr := serve(t, seeder)
	blocked := mustBlocklist(t, "127.0.0.0/8\n")

	// Only a blocked hint: the error names the blocklist, so the
	// operator knows why nobody was asked.
	_, err := FetchManifestWithBlocklist(context.Background(), m.RootHash,
		[]string{addr}, 5*time.Second, blocked)
	if !errors.Is(err, ErrPeerBlocked) {
		t.Fatalf("fetch from blocked peer err = %v, want ErrPeerBlocked in chain", err)
	}

	// A blocked hint in front of an allowed one is skipped, not
	// fatal. (The allowed copy is the same seeder reached via an
	// allow exception.)
	allowed := mustBlocklist(t, "127.0.0.0/8\n!127.0.0.1\n")
	got, err := FetchManifestWithBlocklist(context.Background(), m.RootHash,
		[]string{"127.0.0.2:6881", addr}, 5*time.Second, allowed)
	if err != nil {
		t.Fatal(err)
	}
	if got.RootHash != m.RootHash {
		t.Fatalf("fetched root %s, want %s", got.RootHash, m.RootHash)
	}
}
