package dht

import (
	"context"
	"testing"
	"time"
)

func TestRandomBucketIDLandsInBucket(t *testing.T) {
	self, err := RandomID()
	if err != nil {
		t.Fatal(err)
	}
	for bucket := 0; bucket < IDSize*8; bucket++ {
		id, err := RandomBucketID(self, bucket)
		if err != nil {
			t.Fatal(err)
		}
		if got := BucketIndex(self, id); got != bucket {
			t.Fatalf("RandomBucketID(_, %d) landed in bucket %d", bucket, got)
		}
		// Prefix before the bucket bit matches self exactly.
		for bit := 0; bit < bucket; bit++ {
			if bitAt(id, bit) != bitAt(self, bit) {
				t.Fatalf("bucket %d: prefix bit %d differs", bucket, bit)
			}
		}
	}
	for _, bad := range []int{-1, IDSize * 8} {
		if _, err := RandomBucketID(self, bad); err == nil {
			t.Errorf("RandomBucketID(_, %d) accepted", bad)
		}
	}
}

func TestPickBucketsSpreadsAndCaps(t *testing.T) {
	stale := make([]int, 256)
	for i := range stale {
		stale[i] = i
	}
	got := pickBuckets(stale, 4)
	if len(got) != 4 {
		t.Fatalf("picked %v", got)
	}
	seen := map[int]bool{}
	for _, b := range got {
		if seen[b] {
			t.Fatalf("duplicate bucket in %v", got)
		}
		seen[b] = true
	}
	if got := pickBuckets([]int{7, 9}, 4); len(got) != 2 {
		t.Fatalf("short list picked %v", got)
	}
}

func TestRefreshEmptyTableIsNoop(t *testing.T) {
	node := listenTestNode(t)
	stats, err := node.Refresh(context.Background(), time.Minute)
	if err != nil || stats != (RefreshStats{}) {
		t.Fatalf("empty refresh = %+v, %v", stats, err)
	}
}

func TestRefreshPingsStaleEvictsDeadKeepsAlive(t *testing.T) {
	node := listenTestNode(t)
	alive := listenTestNode(t)
	gone := listenTestNode(t)
	goneAddr := gone.Addr()
	gone.Close()
	node.queryTimeout = 300 * time.Millisecond

	// Both loaded as unverified hints: stale by construction.
	node.routing.addSeen(Contact{ID: alive.ID(), Addr: alive.Addr()}, time.Time{})
	node.routing.addSeen(Contact{ID: contact(42, 0).ID, Addr: goneAddr}, time.Time{})

	stats, err := node.Refresh(context.Background(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Checked != 2 || stats.Alive != 1 || stats.Removed != 1 || stats.Replaced != 0 {
		t.Fatalf("stats = %+v", stats)
	}
	if node.Routing().Len() != 1 {
		t.Fatalf("table holds %d, want only the alive node", node.Routing().Len())
	}
	// The survivor was heard from during refresh: no longer stale.
	if stale := node.Routing().Stale(time.Now().Add(-time.Minute)); len(stale) != 0 {
		t.Fatalf("alive contact still stale: %v", stale)
	}
	if stats.Buckets == 0 {
		t.Fatal("no stale buckets explored")
	}
}

func TestRefreshReplacesReusedAddress(t *testing.T) {
	node := listenTestNode(t)
	real := listenTestNode(t)
	// A saved contact whose address now answers as a different
	// node (restarted with a fresh ID): the ghost must be evicted
	// and the real ID learned.
	ghost := contact(77, 0)
	node.routing.addSeen(Contact{ID: ghost.ID, Addr: real.Addr()}, time.Time{})
	stats, err := node.Refresh(context.Background(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Replaced != 1 || stats.Alive != 0 {
		t.Fatalf("stats = %+v", stats)
	}
	for _, c := range node.Routing().Contacts() {
		if c.ID == ghost.ID {
			t.Fatal("ghost contact survived refresh")
		}
	}
	found := false
	for _, c := range node.Routing().Contacts() {
		if c.ID == real.ID() {
			found = true
		}
	}
	if !found {
		t.Fatal("real node not learned during refresh")
	}
}

func TestRefreshLeavesFreshContactsAlone(t *testing.T) {
	node := listenTestNode(t)
	peer := listenTestNode(t)
	if _, err := node.Ping(context.Background(), peer.Addr()); err != nil {
		t.Fatal(err)
	}
	stats, err := node.Refresh(context.Background(), time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if stats.Checked != 0 || stats.Removed != 0 {
		t.Fatalf("fresh contact was pinged: %+v", stats)
	}
}

func TestRefreshCancelledDoesNotEvict(t *testing.T) {
	node := listenTestNode(t)
	node.routing.addSeen(contact(55, 7999), time.Time{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stats, err := node.Refresh(ctx, time.Minute)
	if err == nil {
		t.Fatal("cancelled refresh returned no error")
	}
	if stats.Removed != 0 || node.Routing().Len() != 1 {
		t.Fatalf("cancelled refresh evicted: stats %+v, table %d", stats, node.Routing().Len())
	}
}
