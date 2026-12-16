package swarm

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/peer"
)

func TestSequentialDownloadRequestsInOrder(t *testing.T) {
	data := fixtureData(512)
	m, src := fixtureManifest(t, data, 64) // 8 pieces
	leecher := fixtureNode(t, m, src, func(int) bool { return false })

	var mu sync.Mutex
	var order []int
	addr := fakePeer(t, m, func(c *peer.Conn, index int) error {
		mu.Lock()
		order = append(order, index)
		mu.Unlock()
		p := m.Pieces[index]
		return c.SendPiece(index, data[p.Offset:p.Offset+p.Length])
	})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// One request in flight and no endgame duplicates: the recorded
	// order is then exactly the picker's choice sequence.
	err := leecher.Download(ctx, []string{addr}, DownloadOptions{
		Sequential:         true,
		MaxInFlightPerPeer: 1,
		NoBlocks:           true,
		NoEndgame:          true,
	})
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	assembleAndCheck(t, leecher, data)
	mu.Lock()
	defer mu.Unlock()
	if len(order) != len(m.Pieces) {
		t.Fatalf("requested %v, want %d pieces", order, len(m.Pieces))
	}
	for i, got := range order {
		if got != i {
			t.Fatalf("request order = %v, want 0..%d in order", order, len(m.Pieces)-1)
		}
	}
}

func TestSequentialDownloadRespectsWantedSet(t *testing.T) {
	data := fixtureData(512)
	m, src := fixtureManifest(t, data, 64)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })

	var mu sync.Mutex
	var order []int
	addr := fakePeer(t, m, func(c *peer.Conn, index int) error {
		mu.Lock()
		order = append(order, index)
		mu.Unlock()
		p := m.Pieces[index]
		return c.SendPiece(index, data[p.Offset:p.Offset+p.Length])
	})

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// A selective download in sequential mode fetches only the wanted
	// pieces, lowest first, however the caller listed them.
	err := leecher.Download(ctx, []string{addr}, DownloadOptions{
		Sequential:         true,
		Wanted:             []int{5, 2, 3},
		MaxInFlightPerPeer: 1,
		NoBlocks:           true,
		NoEndgame:          true,
	})
	if err != nil {
		t.Fatalf("Download: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	want := []int{2, 3, 5}
	if len(order) != len(want) {
		t.Fatalf("requested %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("request order = %v, want %v", order, want)
		}
	}
	if leecher.Store().Count() != len(want) {
		t.Fatalf("held %d pieces, want %d", leecher.Store().Count(), len(want))
	}
}

// Web-seed workers claim through the same picker, so a sequential
// download range-fetches from the start of the file too — and a piece
// a peer is already fetching is skipped, not duplicated.
func TestSequentialWebSeedClaimsInOrder(t *testing.T) {
	data := fixtureData(512)
	m, src := fixtureManifest(t, data, 64)
	node := fixtureNode(t, m, src, func(i int) bool { return i == 0 }) // piece 0 held
	d := &download{
		node:      node,
		wanted:    []int{0, 1, 2, 3, 4, 5, 6, 7},
		picker:    NewPickerWithStrategy(len(m.Pieces), Sequential),
		inflight:  map[int]map[*dlPeer]time.Time{2: {}},
		webClaims: map[int]bool{},
		webFailed: map[int]bool{},
		changed:   make(chan struct{}),
	}
	// Piece 0 is held and piece 2 is in flight from a peer, so the
	// first claim is 1 and the next is 3.
	for _, want := range []int{1, 3, 4} {
		got, _, ok := d.claimWebPiece()
		if !ok || got != want {
			t.Fatalf("claimWebPiece = %d, %v; want %d", got, ok, want)
		}
	}
}
