package dht

import (
	"context"
	"fmt"
	"testing"
)

// A small mesh: one bootstrap node everyone joins through, a
// seeder that announces, and a leecher that must find it knowing
// only the bootstrap address and the root hash.
func TestBootstrapAnnounceAndLookup(t *testing.T) {
	bootstrap := listenTestNode(t)
	seeder := listenTestNode(t)
	leecher := listenTestNode(t)
	ctx := context.Background()
	root := mustID(t, fmt.Sprintf("%064x", 20261214))

	if err := seeder.Bootstrap(ctx, []string{bootstrap.Addr()}); err != nil {
		t.Fatal(err)
	}
	accepted, err := seeder.Announce(ctx, root, 6881)
	if err != nil {
		t.Fatal(err)
	}
	if accepted < 1 {
		t.Fatalf("announce accepted by %d nodes", accepted)
	}

	if err := leecher.Bootstrap(ctx, []string{bootstrap.Addr()}); err != nil {
		t.Fatal(err)
	}
	peers, err := leecher.LookupPeers(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range peers {
		if p == "127.0.0.1:6881" {
			found = true
		}
	}
	if !found {
		t.Fatalf("lookup returned %v, seeder missing", peers)
	}

	// A root nobody announced: empty answer, no error.
	peers, err = leecher.LookupPeers(ctx, mustID(t, fmt.Sprintf("%064x", 777)))
	if err != nil || len(peers) != 0 {
		t.Fatalf("unknown root: peers %v err %v", peers, err)
	}
}

// Multi-hop: nodes join through different bootstraps so the
// leecher's table starts out not containing the holder of the
// announce; the iterative walk has to route toward the key.
func TestLookupRoutesAcrossMesh(t *testing.T) {
	ctx := context.Background()
	nodes := make([]*Node, 6)
	for i := range nodes {
		nodes[i] = listenTestNode(t)
	}
	// Chain-join: node i bootstraps through node i-1, so knowledge
	// spreads one hop at a time.
	for i := 1; i < len(nodes); i++ {
		if err := nodes[i].Bootstrap(ctx, []string{nodes[i-1].Addr()}); err != nil {
			t.Fatalf("bootstrap %d: %v", i, err)
		}
	}
	root := mustID(t, fmt.Sprintf("%064x", 424242))
	if _, err := nodes[5].Announce(ctx, root, 6999); err != nil {
		t.Fatal(err)
	}
	peers, err := nodes[0].LookupPeers(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range peers {
		if p == "127.0.0.1:6999" {
			found = true
		}
	}
	if !found {
		t.Fatalf("mesh lookup returned %v", peers)
	}
}

func TestBootstrapAndLookupErrors(t *testing.T) {
	n := listenTestNode(t)
	ctx := context.Background()
	if err := n.Bootstrap(ctx, nil); err == nil {
		t.Fatal("bootstrap with no addresses succeeded")
	}
	root := mustID(t, fmt.Sprintf("%064x", 1))
	if _, err := n.LookupPeers(ctx, root); err == nil {
		t.Fatal("lookup with empty routing table succeeded")
	}
	if _, err := n.Announce(ctx, root, 0); err == nil {
		t.Fatal("announce with port 0 succeeded")
	}
	if _, err := n.Announce(ctx, root, 6881); err == nil {
		t.Fatal("announce with empty routing table succeeded")
	}
}
