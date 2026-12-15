package swarm

import (
	"fmt"
	"testing"
)

func pexNode(t *testing.T) *Node {
	t.Helper()
	data := fixtureData(256)
	m, src := fixtureManifest(t, data, 64)
	return fixtureNode(t, m, src, nil)
}

func TestPeerExchangeRegistryBasics(t *testing.T) {
	n := pexNode(t)
	if err := n.ConfigureAdvertiseAddr("EXAMPLE.com:06881"); err != nil {
		t.Fatal(err)
	}
	if got := n.AdvertiseAddr(); got != "example.com:6881" {
		t.Fatalf("advertise = %q", got)
	}
	if err := n.ConfigureAdvertiseAddr("0.0.0.0:6881"); err == nil {
		t.Fatal("unspecified advertise accepted")
	}
	if got := n.AdvertiseAddr(); got != "example.com:6881" {
		t.Fatalf("failed configure changed advertise to %q", got)
	}

	fresh := n.learnPeers([]string{"127.0.0.1:7001", "example.com:6881", "bad addr", "127.0.0.1:7002"}, nil)
	if len(fresh) != 2 {
		t.Fatalf("fresh = %v, want the two dialable peers (self and garbage skipped)", fresh)
	}
	// Re-learning is not new, and does not double-count.
	if fresh := n.learnPeers([]string{"127.0.0.1:7001"}, nil); len(fresh) != 0 {
		t.Fatalf("re-learn fresh = %v", fresh)
	}
	s := n.Stats()
	if s.PeerExchangeLearned != 2 || s.KnownPeers != 2 {
		t.Fatalf("stats learned=%d known=%d, want 2/2", s.PeerExchangeLearned, s.KnownPeers)
	}
	// Snapshot leads with our own address and excludes the recipient.
	snap := n.peerExchangeSnapshot("127.0.0.1:7001")
	if len(snap) != 2 || snap[0] != "example.com:6881" || snap[1] != "127.0.0.1:7002" {
		t.Fatalf("snapshot = %v", snap)
	}
}

func TestPeerExchangeRegistryBounded(t *testing.T) {
	n := pexNode(t)
	for i := 0; i < maxKnownPeers+50; i++ {
		n.learnPeers([]string{fmt.Sprintf("127.0.0.1:%d", 20000+i)}, nil)
	}
	if got := len(n.KnownPeers()); got != maxKnownPeers {
		t.Fatalf("known peers = %d, want cap %d", got, maxKnownPeers)
	}
	// The freshest survive eviction.
	found := false
	for _, addr := range n.KnownPeers() {
		if addr == fmt.Sprintf("127.0.0.1:%d", 20000+maxKnownPeers+49) {
			found = true
		}
	}
	if !found {
		t.Fatal("freshest address was evicted")
	}
	// Snapshot never exceeds the wire cap.
	if snap := n.peerExchangeSnapshot(""); len(snap) > 50 {
		t.Fatalf("snapshot has %d addresses, wire cap is 50", len(snap))
	}
}

func TestPeerExchangeDisabledLearnsAndSendsNothing(t *testing.T) {
	n := pexNode(t)
	if err := n.ConfigureAdvertiseAddr("127.0.0.1:6881"); err != nil {
		t.Fatal(err)
	}
	n.ConfigurePeerExchange(false)
	if fresh := n.learnPeers([]string{"127.0.0.1:7001"}, nil); fresh != nil {
		t.Fatalf("disabled learn returned %v", fresh)
	}
	if len(n.KnownPeers()) != 0 || n.peerExchangeSnapshot("") != nil {
		t.Fatal("disabled node kept or would send gossip")
	}
	// Re-enabling resumes learning.
	n.ConfigurePeerExchange(true)
	if fresh := n.learnPeers([]string{"127.0.0.1:7001"}, nil); len(fresh) != 1 {
		t.Fatalf("re-enabled learn = %v", fresh)
	}
}
