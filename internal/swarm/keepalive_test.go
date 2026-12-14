package swarm

import (
	"encoding/binary"
	"net"
	"testing"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/peer"
)

// A registered connection emits keep-alive frames (zero-length) on
// the configured interval, and stops when unregistered — an idle
// but healthy peer must not look stalled.
func TestKeepAliveLoopSendsAndStops(t *testing.T) {
	data := fixtureData(128)
	m, src := fixtureManifest(t, data, 64)
	node := fixtureNode(t, m, src, nil)
	node.ConfigureKeepAlive(20 * time.Millisecond)

	root, err := peer.RootHashFromHex(m.RootHash)
	if err != nil {
		t.Fatal(err)
	}
	endA, endB := net.Pipe()
	idA, _ := peer.NewPeerID()
	idB, _ := peer.NewPeerID()
	peerDone := make(chan struct{})
	go func() {
		defer close(peerDone)
		_, _ = peer.ExchangeHandshake(endB, root, idB, 5*time.Second)
	}()
	conn, err := peer.ExchangeHandshake(endA, root, idA, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	<-peerDone
	defer conn.Close()
	defer endB.Close()

	node.register(conn)
	// Read raw frames off the other end: a keep-alive is exactly
	// a 4-byte zero length prefix.
	frame := make([]byte, 4)
	for i := 0; i < 3; i++ {
		_ = endB.SetReadDeadline(time.Now().Add(2 * time.Second))
		if _, err := endB.Read(frame); err != nil {
			t.Fatalf("reading keep-alive %d: %v", i, err)
		}
		if n := binary.BigEndian.Uint32(frame); n != 0 {
			t.Fatalf("frame length = %d, want 0 (keep-alive)", n)
		}
	}

	node.unregister(conn)
	// One frame may already be in flight; drain it, then the
	// pipe must stay silent.
	_ = endB.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
	if _, err := endB.Read(frame); err == nil {
		_ = endB.SetReadDeadline(time.Now().Add(150 * time.Millisecond))
		if _, err := endB.Read(frame); err == nil {
			t.Fatal("keep-alives continued after unregister")
		}
	}
}

// Disabling keep-alives (interval <= 0) registers no sender.
func TestKeepAliveDisabled(t *testing.T) {
	data := fixtureData(128)
	m, src := fixtureManifest(t, data, 64)
	node := fixtureNode(t, m, src, nil)
	if node.keepAliveInterval != DefaultKeepAliveInterval {
		t.Fatalf("default interval = %v, want %v", node.keepAliveInterval, DefaultKeepAliveInterval)
	}
	node.ConfigureKeepAlive(0)
	if node.keepAliveInterval != 0 {
		t.Fatalf("interval = %v after disabling, want 0", node.keepAliveInterval)
	}
}
