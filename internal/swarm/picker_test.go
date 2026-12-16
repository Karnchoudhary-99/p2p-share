package swarm

import "testing"

// firstTie makes tie-breaking deterministic: always the first of the
// equally rare candidates, which Pick collects in candidate order.
func firstTie(n int) int { return 0 }

func TestPickerPicksRarest(t *testing.T) {
	p := NewPickerWithRand(5, firstTie)
	// Availability: piece 0 held by 3 peers, 1 by 1, 2 by 2, 3 by 1,
	// 4 by none (nobody claims it, so it is never a candidate in
	// practice — but if offered, it is the rarest of all).
	for i := 0; i < 3; i++ {
		p.Observe(0)
	}
	p.Observe(1)
	p.Observe(2)
	p.Observe(2)
	p.Observe(3)

	if got, ok := p.Pick([]int{0, 1, 2, 3}, nil); !ok || got != 1 {
		t.Fatalf("Pick = %d, %v; want rarest piece 1 (tie with 3, first wins)", got, ok)
	}
	// Once piece 1 is in flight, the next rarest is 3.
	if got, ok := p.Pick([]int{0, 1, 2, 3}, map[int]bool{1: true}); !ok || got != 3 {
		t.Fatalf("Pick excluding 1 = %d, %v; want 3", got, ok)
	}
	// Excluding both rare pieces leaves 2 (availability 2) over 0 (3).
	if got, ok := p.Pick([]int{0, 1, 2, 3}, map[int]bool{1: true, 3: true}); !ok || got != 2 {
		t.Fatalf("Pick excluding 1,3 = %d, %v; want 2", got, ok)
	}
	if p.Availability(0) != 3 || p.Availability(4) != 0 || p.NumPieces() != 5 {
		t.Fatalf("availability bookkeeping wrong: %v", p.avail)
	}
}

func TestPickerTieBreakUsesRand(t *testing.T) {
	// All candidates equally rare: the injected rand decides, so a
	// swarm of leechers spreads across pieces instead of herding.
	lastTie := func(n int) int { return n - 1 }
	p := NewPickerWithRand(4, lastTie)
	for i := 0; i < 4; i++ {
		p.Observe(i)
	}
	if got, ok := p.Pick([]int{0, 1, 2, 3}, nil); !ok || got != 3 {
		t.Fatalf("Pick = %d, %v; want last tie 3", got, ok)
	}
}

func TestPickerForgetAndBounds(t *testing.T) {
	p := NewPickerWithRand(3, firstTie)
	p.Observe(1)
	p.Observe(1)
	p.Forget(1)
	if p.Availability(1) != 1 {
		t.Fatalf("availability after forget = %d, want 1", p.Availability(1))
	}
	// Double-forget floors at zero instead of going negative.
	p.Forget(1)
	p.Forget(1)
	if p.Availability(1) != 0 {
		t.Fatalf("availability after double forget = %d, want 0", p.Availability(1))
	}
	// Out-of-range observations and picks are ignored, not panics.
	p.Observe(-1)
	p.Observe(99)
	p.Forget(-1)
	if _, ok := p.Pick([]int{-1, 99}, nil); ok {
		t.Fatal("Pick accepted only out-of-range candidates")
	}
	if _, ok := p.Pick(nil, nil); ok {
		t.Fatal("Pick with no candidates succeeded")
	}
	if _, ok := p.Pick([]int{0, 1}, map[int]bool{0: true, 1: true}); ok {
		t.Fatal("Pick with everything excluded succeeded")
	}
	// A peer leaving makes its pieces rarer, so they get picked first.
	p.Observe(0)
	p.Observe(0)
	p.Observe(2)
	if got, _ := p.Pick([]int{0, 2}, nil); got != 2 {
		t.Fatalf("Pick = %d, want rarer piece 2", got)
	}
}

func TestPickerSequentialPicksLowest(t *testing.T) {
	p := NewPickerWithStrategy(6, Sequential)
	if p.Strategy() != Sequential || p.Strategy().String() != "sequential" {
		t.Fatalf("strategy = %v, want sequential", p.Strategy())
	}
	// Availability says piece 5 is rarest and piece 2 is everywhere;
	// sequential ignores that and takes the lowest candidate.
	p.Observe(5)
	for i := 0; i < 4; i++ {
		p.Observe(2)
	}
	if got, ok := p.Pick([]int{5, 2, 4}, nil); !ok || got != 2 {
		t.Fatalf("Pick = %d, %v; want lowest candidate 2", got, ok)
	}
	// In-flight pieces are skipped, so a pipeline fills in order.
	if got, ok := p.Pick([]int{5, 2, 4}, map[int]bool{2: true}); !ok || got != 4 {
		t.Fatalf("Pick excluding 2 = %d, %v; want 4", got, ok)
	}
	// A gap in what peers claim is not a stall: the lowest offered
	// piece wins even when lower pieces are unheld.
	if got, ok := p.Pick([]int{5, 3}, nil); !ok || got != 3 {
		t.Fatalf("Pick with gap = %d, %v; want 3", got, ok)
	}
	if _, ok := p.Pick([]int{-1, 99}, nil); ok {
		t.Fatal("sequential Pick accepted only out-of-range candidates")
	}
	if _, ok := p.Pick([]int{1}, map[int]bool{1: true}); ok {
		t.Fatal("sequential Pick with everything excluded succeeded")
	}
}

func TestPickerStrategyDefaultsToRarestFirst(t *testing.T) {
	if got := NewPicker(3).Strategy(); got != RarestFirst {
		t.Fatalf("NewPicker strategy = %v, want rarest-first", got)
	}
	// An unrecognised strategy value must not change the default.
	if got := NewPickerWithStrategy(3, Strategy(99)).Strategy(); got != RarestFirst {
		t.Fatalf("unknown strategy = %v, want rarest-first", got)
	}
	if RarestFirst.String() != "rarest-first" {
		t.Fatalf("RarestFirst.String() = %q", RarestFirst.String())
	}
}
