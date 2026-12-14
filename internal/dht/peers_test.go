package dht

import (
	"fmt"
	"testing"
	"time"
)

func TestPeerStoreAddGetExpire(t *testing.T) {
	store := NewPeerStore(time.Minute)
	now := time.Unix(1700000000, 0)
	store.now = func() time.Time { return now }
	root := mustID(t, fmt.Sprintf("%064x", 42))

	if !store.Add(root, "127.0.0.1:6881") || !store.Add(root, "127.0.0.1:6880") {
		t.Fatal("add rejected")
	}
	if store.Add(root, "not-an-addr") {
		t.Fatal("malformed address stored")
	}
	got := store.Get(root)
	if len(got) != 2 || got[0] != "127.0.0.1:6880" || got[1] != "127.0.0.1:6881" {
		t.Fatalf("Get = %v", got)
	}
	if other := store.Get(mustID(t, fmt.Sprintf("%064x", 43))); len(other) != 0 {
		t.Fatalf("unknown root returned %v", other)
	}

	// Refresh one, let the other expire.
	now = now.Add(50 * time.Second)
	store.Add(root, "127.0.0.1:6881")
	now = now.Add(20 * time.Second) // 6880 expired, 6881 refreshed
	got = store.Get(root)
	if len(got) != 1 || got[0] != "127.0.0.1:6881" {
		t.Fatalf("after expiry Get = %v", got)
	}
	now = now.Add(2 * time.Minute)
	if got := store.Get(root); len(got) != 0 || store.Roots() != 0 {
		t.Fatalf("fully expired: %v roots %d", got, store.Roots())
	}
}

func TestPeerStoreCaps(t *testing.T) {
	store := NewPeerStore(time.Minute)
	root := mustID(t, fmt.Sprintf("%064x", 7))
	for i := 0; i < MaxPeersPerRoot; i++ {
		if !store.Add(root, fmt.Sprintf("127.0.0.1:%d", 10000+i)) {
			t.Fatalf("add %d rejected before cap", i)
		}
	}
	if store.Add(root, "127.0.0.1:59999") {
		t.Fatal("address accepted beyond MaxPeersPerRoot")
	}
	// Refreshing an existing address still works at the cap.
	if !store.Add(root, "127.0.0.1:10000") {
		t.Fatal("refresh rejected at cap")
	}
}
