package swarm

import (
	"net"
	"testing"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
	"github.com/Karnchoudhary-99/p2p-share/internal/peer"
)

// dialRaw connects a raw protocol peer to a serving node and consumes
// the node's bitfield, leaving the connection choked and uninterested.
func dialRaw(t *testing.T, addr string, m *manifest.Manifest) *peer.Conn {
	t.Helper()
	raw, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	root, _ := peer.RootHashFromHex(m.RootHash)
	id, _ := peer.NewPeerID()
	c, err := peer.ExchangeHandshake(raw, root, id, HandshakeTimeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	msg, err := c.Recv()
	if err != nil || msg.Type != peer.MsgBitfield {
		t.Fatalf("first message = %v %v, want bitfield", msg, err)
	}
	return c
}

func TestChokedPeerRequestsIgnoredUntilUnchoked(t *testing.T) {
	data := fixtureData(256)
	m, src := fixtureManifest(t, data, 64)
	seeder := fixtureNode(t, m, src, nil)
	addr := serve(t, seeder)
	c := dialRaw(t, addr, m)

	// No interest announced: still choked, request ignored (not
	// fatal — the connection stays usable).
	if err := c.SendRequest(0); err != nil {
		t.Fatal(err)
	}
	c.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	if msg, err := c.Recv(); err == nil {
		t.Fatalf("choked request answered with %s", msg.Type)
	}
	c.SetReadDeadline(time.Time{})

	// Interest earns an unchoke in a swarm this small, and the same
	// request is then served.
	if err := c.SendInterested(); err != nil {
		t.Fatal(err)
	}
	msg, err := c.Recv()
	if err != nil || msg.Type != peer.MsgUnchoke {
		t.Fatalf("after interested = %v %v, want unchoke", msg, err)
	}
	if err := c.SendRequest(0); err != nil {
		t.Fatal(err)
	}
	msg, err = c.Recv()
	if err != nil || msg.Type != peer.MsgPiece {
		t.Fatalf("request after unchoke = %v %v, want piece", msg, err)
	}
}

func TestChokeSlotsLimitUnchokedPeers(t *testing.T) {
	data := fixtureData(256)
	m, src := fixtureManifest(t, data, 64)
	seeder := fixtureNode(t, m, src, nil)
	// One merit slot; with the optimistic slot, at most two of three
	// interested peers may be unchoked at once.
	seeder.ConfigureChoking(ChokeConfig{Slots: 1})
	addr := serve(t, seeder)

	peers := make([]*peer.Conn, 3)
	for i := range peers {
		peers[i] = dialRaw(t, addr, m)
		if err := peers[i].SendInterested(); err != nil {
			t.Fatal(err)
		}
	}
	// Give the event-driven rechokes a moment to settle, then count
	// unchokes actually received. A peer may see an unchoke followed
	// by a choke as later peers arrive, so count the final state.
	time.Sleep(300 * time.Millisecond)
	unchoked := 0
	for _, c := range peers {
		state := false // choked
		for {
			c.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
			msg, err := c.Recv()
			if err != nil {
				break
			}
			switch msg.Type {
			case peer.MsgUnchoke:
				state = true
			case peer.MsgChoke:
				state = false
			}
		}
		c.SetReadDeadline(time.Time{})
		if state {
			unchoked++
		}
	}
	if unchoked != 2 {
		t.Fatalf("unchoked peers = %d, want 2 (1 merit + 1 optimistic)", unchoked)
	}
}
