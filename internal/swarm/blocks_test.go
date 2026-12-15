package swarm

import (
	"bytes"
	"testing"

	"github.com/Karnchoudhary-99/p2p-share/internal/peer"
)

func TestPartialPieceAssembly(t *testing.T) {
	data := bytes.Repeat([]byte("abcd"), 10000) // 40000 bytes
	p := newPartialPiece(5, len(data), 16384)
	if got := len(p.missing()); got != 3 {
		t.Fatalf("missing blocks = %d, want 3", got)
	}
	// Out of order, last (short) block first.
	a, b := &dlPeer{}, &dlPeer{}
	added, complete, err := p.add(32768, data[32768:], a)
	if err != nil || !added || complete {
		t.Fatalf("add last: added=%v complete=%v err=%v", added, complete, err)
	}
	// Duplicate is not new and does not complete anything.
	added, complete, err = p.add(32768, data[32768:], b)
	if err != nil || added || complete {
		t.Fatalf("add duplicate: added=%v complete=%v err=%v", added, complete, err)
	}
	if p.soleContributor() != a {
		t.Error("duplicate sender must not become a contributor")
	}
	// Missing now names exactly the two remaining blocks.
	missing := p.missing()
	if len(missing) != 2 || missing[0].Begin != 0 || missing[1].Begin != 16384 {
		t.Fatalf("missing = %+v", missing)
	}
	if _, _, err := p.add(0, data[:16384], b); err != nil {
		t.Fatal(err)
	}
	if p.soleContributor() != nil {
		t.Error("two contributors: soleContributor must be nil")
	}
	added, complete, err = p.add(16384, data[16384:32768], a)
	if err != nil || !added || !complete || !p.complete() {
		t.Fatalf("add final: added=%v complete=%v err=%v", added, complete, err)
	}
	if !bytes.Equal(p.buf, data) {
		t.Error("assembled piece differs from original")
	}
	if len(p.missing()) != 0 {
		t.Error("complete piece still reports missing blocks")
	}
}

func TestPartialPieceRejectsOffGridBlocks(t *testing.T) {
	p := newPartialPiece(0, 40000, 16384)
	for _, tc := range []struct {
		begin int
		data  []byte
	}{
		{-16384, make([]byte, 16384)},
		{100, make([]byte, 16384)},   // unaligned
		{49152, make([]byte, 16384)}, // past the end
		{40000, make([]byte, 1)},     // at the end
		{0, make([]byte, 100)},       // short for its offset
		{32768, make([]byte, 16384)}, // last block must be 7232
		{0, make([]byte, 20000)},     // long for its offset
	} {
		if _, _, err := p.add(tc.begin, tc.data, nil); err == nil {
			t.Errorf("add(begin=%d, %d bytes) succeeded", tc.begin, len(tc.data))
		}
	}
	if p.received != 0 {
		t.Error("rejected blocks were counted")
	}
}

func TestBlockRequestsForAndNormalise(t *testing.T) {
	reqs := blockRequestsFor(2, 100, 16384)
	if len(reqs) != 1 || reqs[0] != (peer.BlockRequest{Index: 2, Begin: 0, Length: 100}) {
		t.Errorf("small piece requests = %+v", reqs)
	}
	if got := normaliseBlockSize(0); got != peer.DefaultBlockSize {
		t.Errorf("default block size = %d", got)
	}
	if got := normaliseBlockSize(10); got != peer.MinBlockSize {
		t.Errorf("clamped low = %d", got)
	}
	if got := normaliseBlockSize(1 << 30); got != peer.MaxBlockLength {
		t.Errorf("clamped high = %d", got)
	}
	if got := normaliseBlockSize(32768); got != 32768 {
		t.Errorf("in-range block size changed to %d", got)
	}
}
