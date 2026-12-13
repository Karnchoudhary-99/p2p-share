package swarm

import (
	"math/rand"
	"testing"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/peer"
)

// fakeConn is a distinct connection identity for policy tests; the
// choker only ever uses connections as map keys.
func fakeConn() *peer.Conn { return &peer.Conn{} }

func testChoker(slots int) *choker {
	ch := newChoker(ChokeConfig{Slots: slots, OptimisticInterval: 30 * time.Second})
	ch.rand = rand.New(rand.NewSource(1))
	return ch
}

func TestChokerUnchokesTopRatesOnly(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	fast, mid, slow, idle := fakeConn(), fakeConn(), fakeConn(), fakeConn()
	ch := testChoker(2)
	got := ch.decide(now, []chokeCandidate{
		{conn: slow, interested: true, rate: 10},
		{conn: fast, interested: true, rate: 100},
		{conn: mid, interested: true, rate: 50},
		// Fastest of all but wants nothing: never eligible.
		{conn: idle, interested: false, rate: 1000},
	})
	if !got[fast] || !got[mid] {
		t.Fatalf("top-2 not unchoked: %v", got)
	}
	if got[idle] {
		t.Fatal("uninterested peer unchoked")
	}
	// slow may hold the optimistic slot, but nobody else may be in.
	if len(got) > 3 {
		t.Fatalf("too many unchoked: %d", len(got))
	}
}

func TestChokerAllInterestedFitInSlots(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	a, b := fakeConn(), fakeConn()
	ch := testChoker(4)
	got := ch.decide(now, []chokeCandidate{
		{conn: a, interested: true},
		{conn: b, interested: true},
	})
	if !got[a] || !got[b] || len(got) != 2 {
		t.Fatalf("small swarm not fully unchoked: %v", got)
	}
	if ch.optimistic != nil {
		t.Fatal("optimistic slot held with nobody choked")
	}
}

func TestChokerTieFavoursAlreadyUnchoked(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	incumbent, challenger := fakeConn(), fakeConn()
	ch := testChoker(1)
	// Equal rates: the incumbent keeps the merit slot instead of
	// flapping. The challenger can only be in via optimism.
	got := ch.decide(now, []chokeCandidate{
		{conn: challenger, interested: true, rate: 10},
		{conn: incumbent, interested: true, unchoked: true, rate: 10},
	})
	if !got[incumbent] {
		t.Fatal("incumbent lost merit slot on a tie")
	}
	if ch.optimistic == incumbent {
		t.Fatal("incumbent also holds optimistic slot")
	}
}

func TestChokerOptimisticRotatesAfterInterval(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	merit, hopeful1, hopeful2 := fakeConn(), fakeConn(), fakeConn()
	ch := testChoker(1)
	cands := []chokeCandidate{
		{conn: merit, interested: true, rate: 100},
		{conn: hopeful1, interested: true, rate: 1},
		{conn: hopeful2, interested: true, rate: 1},
	}
	got := ch.decide(now, cands)
	first := ch.optimistic
	if first == nil || first == merit || !got[first] {
		t.Fatalf("no optimistic unchoke among choked peers: %v", got)
	}
	// Inside the interval the incumbent keeps the slot.
	ch.decide(now.Add(10*time.Second), cands)
	if ch.optimistic != first {
		t.Fatal("optimistic slot rotated early")
	}
	// After the interval it is re-drawn (tenure resets even if the
	// same peer happens to be picked again).
	ch.decide(now.Add(31*time.Second), cands)
	if !ch.optimisticSince.Equal(now.Add(31 * time.Second)) {
		t.Fatal("optimistic tenure not reset after interval")
	}
}

func TestChokerOptimisticDroppedWhenPeerLeaves(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	merit, hopeful := fakeConn(), fakeConn()
	ch := testChoker(1)
	ch.decide(now, []chokeCandidate{
		{conn: merit, interested: true, rate: 100},
		{conn: hopeful, interested: true, rate: 1},
	})
	if ch.optimistic != hopeful {
		t.Fatal("hopeful did not get optimistic slot")
	}
	// Hopeful disconnects (absent from candidates): slot clears
	// rather than pointing at a dead connection.
	got := ch.decide(now.Add(time.Second), []chokeCandidate{
		{conn: merit, interested: true, rate: 100},
	})
	if ch.optimistic != nil {
		t.Fatal("optimistic slot kept for departed peer")
	}
	if len(got) != 1 || !got[merit] {
		t.Fatalf("unexpected unchoke set: %v", got)
	}
}
