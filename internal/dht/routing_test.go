package dht

import (
	"fmt"
	"testing"
	"time"
)

func contact(idByte byte, port int) Contact {
	var id ID
	id[IDSize-1] = idByte
	return Contact{ID: id, Addr: fmt.Sprintf("127.0.0.1:%d", port)}
}

func TestRoutingAddRefreshAndReject(t *testing.T) {
	self := ID{}
	table := NewRoutingTable(self)
	if !table.Add(contact(1, 6881)) {
		t.Fatal("add rejected")
	}
	// Same ID, new address: refreshed, not duplicated.
	if !table.Add(contact(1, 6882)) || table.Len() != 1 {
		t.Fatalf("refresh: len %d", table.Len())
	}
	if got := table.Closest(self, 1); len(got) != 1 || got[0].Addr != "127.0.0.1:6882" {
		t.Fatalf("closest = %+v", got)
	}
	// Self, zero and malformed contacts never enter the table.
	for _, c := range []Contact{
		{ID: self, Addr: "127.0.0.1:6881"},
		{ID: ID{}, Addr: "127.0.0.1:6881"},
		{ID: contact(2, 0).ID, Addr: "no-port"},
		{ID: contact(3, 0).ID, Addr: "127.0.0.1:0"},
		{ID: contact(4, 0).ID, Addr: ":6881"},
	} {
		if table.Add(c) {
			t.Errorf("Add(%+v) accepted", c)
		}
	}
	if table.Len() != 1 {
		t.Fatalf("len = %d after rejects", table.Len())
	}
}

func TestRoutingBucketFullDropsNewcomer(t *testing.T) {
	table := NewRoutingTable(ID{})
	// IDs 0x80, 0x81, ... in the first byte all differ from zero
	// in bit 0, so all land in bucket 0.
	for i := 0; i < BucketSize; i++ {
		var id ID
		id[0] = 0x80 | byte(i)
		if !table.Add(Contact{ID: id, Addr: fmt.Sprintf("127.0.0.1:%d", 7000+i)}) {
			t.Fatalf("add %d rejected before bucket full", i)
		}
	}
	var extra ID
	extra[0] = 0x80 | byte(BucketSize)
	if table.Add(Contact{ID: extra, Addr: "127.0.0.1:7999"}) {
		t.Fatal("newcomer accepted into a full bucket")
	}
	if table.Len() != BucketSize {
		t.Fatalf("len = %d", table.Len())
	}
	// Removing one frees a slot.
	var first ID
	first[0] = 0x80
	table.Remove(first)
	if !table.Add(Contact{ID: extra, Addr: "127.0.0.1:7999"}) {
		t.Fatal("add after remove rejected")
	}
}

func TestRoutingClosestOrdersByDistance(t *testing.T) {
	table := NewRoutingTable(ID{})
	for _, b := range []byte{0x40, 0x01, 0x10, 0x02} {
		var id ID
		id[IDSize-1] = b
		table.Add(Contact{ID: id, Addr: fmt.Sprintf("127.0.0.1:%d", 7100+int(b))})
	}
	got := table.Closest(ID{}, 3)
	if len(got) != 3 {
		t.Fatalf("closest len %d", len(got))
	}
	want := []byte{0x01, 0x02, 0x10}
	for i, b := range want {
		if got[i].ID[IDSize-1] != b {
			t.Fatalf("closest[%d] last byte %#x, want %#x", i, got[i].ID[IDSize-1], b)
		}
	}
	if table.Closest(ID{}, 0) != nil {
		t.Fatal("Closest(_, 0) not nil")
	}
}

func TestValidateAddr(t *testing.T) {
	for _, ok := range []string{"127.0.0.1:6881", "example.com:1", "[::1]:6881"} {
		if err := ValidateAddr(ok); err != nil {
			t.Errorf("ValidateAddr(%q): %v", ok, err)
		}
	}
	for _, bad := range []string{"", "host", ":6881", "host:0", "host:65536", "ho st:6881", "host:abc"} {
		if err := ValidateAddr(bad); err == nil {
			t.Errorf("ValidateAddr(%q) accepted", bad)
		}
	}
}

func TestRoutingContactsSnapshotSorted(t *testing.T) {
	table := NewRoutingTable(ID{})
	for _, b := range []byte{0x30, 0x10, 0x20} {
		table.Add(contact(b, 7200+int(b)))
	}
	got := table.Contacts()
	if len(got) != 3 {
		t.Fatalf("contacts len %d", len(got))
	}
	for i, want := range []byte{0x10, 0x20, 0x30} {
		if got[i].ID[IDSize-1] != want {
			t.Fatalf("contacts[%d] last byte %#x, want %#x (sorted by ID)", i, got[i].ID[IDSize-1], want)
		}
	}
	// The snapshot is a copy: mutating it must not touch the table.
	got[0].Addr = "127.0.0.1:1"
	if table.Contacts()[0].Addr == "127.0.0.1:1" {
		t.Fatal("Contacts snapshot aliases table state")
	}
}

func TestRoutingStaleTracksLastSeen(t *testing.T) {
	table := NewRoutingTable(ID{})
	now := time.Unix(1_700_000_000, 0)
	table.now = func() time.Time { return now }
	table.Add(contact(1, 7301)) // heard from at t0
	now = now.Add(10 * time.Minute)
	table.Add(contact(2, 7302)) // heard from at t0+10m
	// A contact loaded from disk was never verified: zero seen.
	if !table.addSeen(contact(3, 7303), time.Time{}) {
		t.Fatal("addSeen rejected")
	}
	stale := table.Stale(now.Add(-5 * time.Minute))
	if len(stale) != 2 {
		t.Fatalf("stale = %v, want the old and the unverified contact", stale)
	}
	// Oldest first: never-verified leads, then the t0 contact.
	if stale[0].ID != contact(3, 0).ID || stale[1].ID != contact(1, 0).ID {
		t.Fatalf("stale order = %v", stale)
	}
	// Hearing from a stale contact again makes it fresh.
	now = now.Add(time.Minute)
	table.Add(contact(1, 7301))
	if stale := table.Stale(now.Add(-5 * time.Minute)); len(stale) != 1 || stale[0].ID != contact(3, 0).ID {
		t.Fatalf("stale after re-add = %v", stale)
	}
}

func TestRoutingStaleBuckets(t *testing.T) {
	table := NewRoutingTable(ID{})
	now := time.Unix(1_700_000_000, 0)
	table.now = func() time.Time { return now }
	// contact(1) differs from zero only in the last bit: bucket 255.
	table.Add(contact(1, 7401))
	stale := table.StaleBuckets(now.Add(-time.Minute))
	if len(stale) != 255 {
		t.Fatalf("stale buckets = %d, want every bucket but 255", len(stale))
	}
	for _, idx := range stale {
		if idx == 255 {
			t.Fatal("fresh bucket 255 reported stale")
		}
	}
	// Once the only contact ages out, its bucket goes stale too.
	if got := table.StaleBuckets(now.Add(time.Minute)); len(got) != 256 {
		t.Fatalf("stale buckets after ageing = %d, want 256", len(got))
	}
}

func TestRoutingRemoveAddr(t *testing.T) {
	table := NewRoutingTable(ID{})
	table.Add(contact(1, 7801))
	table.Add(contact(2, 7801)) // same addr, different ID: a ghost pair
	table.Add(contact(3, 7803))
	if removed := table.RemoveAddr("127.0.0.1:7801"); removed != 2 {
		t.Fatalf("removed %d, want 2", removed)
	}
	if table.Len() != 1 || table.Contacts()[0].ID != contact(3, 0).ID {
		t.Fatalf("table after RemoveAddr = %v", table.Contacts())
	}
	if removed := table.RemoveAddr("127.0.0.1:9999"); removed != 0 {
		t.Fatalf("removed %d for unknown addr", removed)
	}
}
