package dht

import (
	"context"
	"fmt"
	"net"
	"testing"
	"time"
)

func listenTestNode(t *testing.T) *Node {
	t.Helper()
	n, err := Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	n.queryTimeout = 2 * time.Second
	t.Cleanup(func() { n.Close() })
	return n
}

func TestPingLearnsContactBothWays(t *testing.T) {
	a := listenTestNode(t)
	b := listenTestNode(t)
	contact, err := a.Ping(context.Background(), b.Addr())
	if err != nil {
		t.Fatal(err)
	}
	if contact.ID != b.ID() {
		t.Fatalf("ping learned %s, want %s", contact.ID, b.ID())
	}
	if a.Routing().Len() != 1 || b.Routing().Len() != 1 {
		t.Fatalf("routing sizes a=%d b=%d, want 1/1", a.Routing().Len(), b.Routing().Len())
	}
}

func TestFindNodeReturnsClosest(t *testing.T) {
	a := listenTestNode(t)
	b := listenTestNode(t)
	c := listenTestNode(t)
	ctx := context.Background()
	if _, err := b.Ping(ctx, c.Addr()); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Ping(ctx, b.Addr()); err != nil {
		t.Fatal(err)
	}
	target := mustID(t, fmt.Sprintf("%064x", 99))
	resp, err := a.query(ctx, b.Addr(), &Message{Type: MsgFindNode, Target: target.String()})
	if err != nil {
		t.Fatal(err)
	}
	// b knows a and c; both come back (bucket size is 8).
	if len(resp.Contacts()) != 2 {
		t.Fatalf("find_node returned %v", resp.Contacts())
	}
}

func TestGetPeersTokenAndAnnounce(t *testing.T) {
	seeder := listenTestNode(t)
	holder := listenTestNode(t)
	leecher := listenTestNode(t)
	ctx := context.Background()
	root := mustID(t, fmt.Sprintf("%064x", 1234))

	// Announce without a token from this holder is rejected.
	_, err := seeder.query(ctx, holder.Addr(), &Message{
		Type: MsgAnnouncePeer, Root: root.String(), Port: 6881, Token: "forged",
	})
	if err == nil {
		t.Fatal("announce with forged token accepted")
	}
	if got := holder.Peers().Get(root); len(got) != 0 {
		t.Fatalf("forged announce stored %v", got)
	}

	// get_peers issues a token (and, with no peers yet, nodes).
	resp, err := seeder.query(ctx, holder.Addr(), &Message{Type: MsgGetPeers, Root: root.String()})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Token == "" {
		t.Fatal("get_peers returned no token")
	}
	if _, err := seeder.query(ctx, holder.Addr(), &Message{
		Type: MsgAnnouncePeer, Root: root.String(), Port: 6881, Token: resp.Token,
	}); err != nil {
		t.Fatalf("announce with issued token: %v", err)
	}

	// A leecher now learns the seeder's TCP address. The host part
	// is the announce datagram's source IP, the port its claim.
	resp, err = leecher.query(ctx, holder.Addr(), &Message{Type: MsgGetPeers, Root: root.String()})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Peers) != 1 || resp.Peers[0] != "127.0.0.1:6881" {
		t.Fatalf("get_peers = %v", resp.Peers)
	}
}

// The token binds an announce to the IP that asked get_peers: the
// same token presented from another IP, or for another root, is
// worthless. Exercised through handle directly so the check does
// not depend on UDP loopback being permitted.
func TestAnnounceTokenBindsIPAndRoot(t *testing.T) {
	holder := listenTestNode(t)
	root := mustID(t, fmt.Sprintf("%064x", 555))
	otherRoot := mustID(t, fmt.Sprintf("%064x", 556))
	asker := &net.UDPAddr{IP: net.ParseIP("192.0.2.10"), Port: 40000}
	stranger := &net.UDPAddr{IP: net.ParseIP("192.0.2.99"), Port: 40000}

	resp := holder.handle(&Message{Type: MsgGetPeers, Root: root.String()}, asker)
	if resp.Token == "" {
		t.Fatal("no token issued")
	}
	announce := func(src *net.UDPAddr, r ID) *Message {
		return holder.handle(&Message{
			Type: MsgAnnouncePeer, Root: r.String(), Port: 6881, Token: resp.Token,
		}, src)
	}
	if got := announce(stranger, root); got.Error == "" {
		t.Fatal("token accepted from a different IP")
	}
	if got := announce(asker, otherRoot); got.Error == "" {
		t.Fatal("token accepted for a different root")
	}
	if got := announce(asker, root); got.Error != "" {
		t.Fatalf("valid announce rejected: %s", got.Error)
	}
	peers := holder.Peers().Get(root)
	if len(peers) != 1 || peers[0] != "192.0.2.10:6881" {
		t.Fatalf("stored peers %v", peers)
	}
}

func TestQueryTimeoutOnSilentAddress(t *testing.T) {
	a := listenTestNode(t)
	a.queryTimeout = 300 * time.Millisecond
	// Nothing listens on this port (freshly closed node).
	gone := listenTestNode(t)
	addr := gone.Addr()
	gone.Close()
	start := time.Now()
	if _, err := a.Ping(context.Background(), addr); err == nil {
		t.Fatal("ping to silent address succeeded")
	}
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("timeout took %s", elapsed)
	}
}

func TestCloseIsIdempotentAndStopsQueries(t *testing.T) {
	n := listenTestNode(t)
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := n.Ping(context.Background(), "127.0.0.1:6881"); err == nil {
		t.Fatal("query on closed node succeeded")
	}
}

func TestPingEvictsGhostAtReusedAddress(t *testing.T) {
	node := listenTestNode(t)
	real := listenTestNode(t)
	ghost := contact(88, 0)
	node.routing.addSeen(Contact{ID: ghost.ID, Addr: real.Addr()}, time.Time{})
	got, err := node.Ping(context.Background(), real.Addr())
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != real.ID() {
		t.Fatalf("ping learned %s, want %s", got.ID, real.ID())
	}
	for _, c := range node.Routing().Contacts() {
		if c.ID == ghost.ID {
			t.Fatal("ghost contact survived ping")
		}
	}
}
