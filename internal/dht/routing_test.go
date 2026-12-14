package dht

import (
	"fmt"
	"testing"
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
