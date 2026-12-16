package swarm

import (
	"context"
	"math"
	"sync/atomic"
	"testing"
	"time"
)

func TestSeedGoalValidate(t *testing.T) {
	for _, g := range []SeedGoal{
		{},
		{Ratio: 2, ContentBytes: 100},
		{Duration: time.Minute},
		{Ratio: 0.5, Duration: time.Hour, ContentBytes: 0},
	} {
		if err := g.Validate(); err != nil {
			t.Fatalf("goal %+v rejected: %v", g, err)
		}
	}
	for _, g := range []SeedGoal{
		{Ratio: -1},
		{Ratio: math.NaN()},
		{Ratio: math.Inf(1)},
		{Duration: -time.Second},
		{ContentBytes: -1},
	} {
		if err := g.Validate(); err == nil {
			t.Fatalf("goal %+v accepted", g)
		}
	}
	if (SeedGoal{}).Enabled() {
		t.Fatal("empty goal reports enabled")
	}
	if !(SeedGoal{Ratio: 1}).Enabled() || !(SeedGoal{Duration: time.Second}).Enabled() {
		t.Fatal("set goal reports disabled")
	}
}

func TestSeedGoalRatioTargetRoundsUp(t *testing.T) {
	g := SeedGoal{Ratio: 1.5, ContentBytes: 101}
	if got := g.TargetBytes(); got != 152 {
		t.Fatalf("target = %d, want 152 (ceil of 151.5)", got)
	}
	if _, ok := g.Reached(151, 0); ok {
		t.Fatal("151 bytes declared ratio 1.5 of 101 met")
	}
	reason, ok := g.Reached(152, 0)
	if !ok || reason != SeedGoalRatio {
		t.Fatalf("152 bytes: reason %q ok %v", reason, ok)
	}
	if got := g.RatioFor(202); got != 2 {
		t.Fatalf("ratio for 202 of 101 = %v, want 2", got)
	}
	if got := g.RatioFor(0); got != 0 {
		t.Fatalf("ratio for no upload = %v", got)
	}
	// A tiny ratio on tiny content still owes a whole byte.
	tiny := SeedGoal{Ratio: 0.001, ContentBytes: 10}
	if got := tiny.TargetBytes(); got != 1 {
		t.Fatalf("tiny target = %d, want 1", got)
	}
}

func TestSeedGoalDurationAndPrecedence(t *testing.T) {
	g := SeedGoal{Ratio: 10, Duration: time.Minute, ContentBytes: 100}
	if _, ok := g.Reached(0, 59*time.Second); ok {
		t.Fatal("duration fired early")
	}
	reason, ok := g.Reached(0, time.Minute)
	if !ok || reason != SeedGoalTime {
		t.Fatalf("at duration: reason %q ok %v", reason, ok)
	}
	// Both halves satisfied at one check: ratio is named.
	reason, ok = g.Reached(1000, time.Hour)
	if !ok || reason != SeedGoalRatio {
		t.Fatalf("both met: reason %q ok %v", reason, ok)
	}
	// Neither half set: never reached, however long or much.
	if _, ok := (SeedGoal{ContentBytes: 100}).Reached(1<<40, 24*time.Hour); ok {
		t.Fatal("empty goal reached")
	}
}

func TestSeedGoalEmptyContentRatioNeverFires(t *testing.T) {
	g := SeedGoal{Ratio: 2, ContentBytes: 0}
	if got := g.TargetBytes(); got != 0 {
		t.Fatalf("empty-content target = %d", got)
	}
	if _, ok := g.Reached(1<<40, time.Hour); ok {
		t.Fatal("empty-content ratio fired")
	}
	if got := g.RatioFor(100); got != 0 {
		t.Fatalf("empty-content ratio = %v", got)
	}
	// The duration half still stops an empty-content seeder.
	g.Duration = time.Minute
	if reason, ok := g.Reached(0, time.Minute); !ok || reason != SeedGoalTime {
		t.Fatalf("empty-content duration: reason %q ok %v", reason, ok)
	}
}

func TestSeedGoalRemaining(t *testing.T) {
	g := SeedGoal{Ratio: 2, Duration: 10 * time.Minute, ContentBytes: 100}
	bytes, wait := g.Remaining(50, 3*time.Minute)
	if bytes != 150 || wait != 7*time.Minute {
		t.Fatalf("remaining = %d bytes, %s; want 150, 7m", bytes, wait)
	}
	bytes, wait = g.Remaining(500, time.Hour)
	if bytes != 0 || wait != 0 {
		t.Fatalf("met goal remaining = %d, %s", bytes, wait)
	}
	bytes, wait = (SeedGoal{}).Remaining(0, 0)
	if bytes != 0 || wait != 0 {
		t.Fatalf("empty goal remaining = %d, %s", bytes, wait)
	}
}

func TestWatchSeedGoalRatioFires(t *testing.T) {
	var uploaded atomic.Int64
	goal := SeedGoal{Ratio: 1, ContentBytes: 100}
	reached := WatchSeedGoal(context.Background(), goal, uploaded.Load, 5*time.Millisecond)
	select {
	case reason := <-reached:
		t.Fatalf("fired early: %q", reason)
	case <-time.After(30 * time.Millisecond):
	}
	uploaded.Store(100)
	select {
	case reason := <-reached:
		if reason != SeedGoalRatio {
			t.Fatalf("reason = %q, want ratio", reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ratio goal never fired")
	}
}

func TestWatchSeedGoalAlreadyMetFiresImmediately(t *testing.T) {
	// A leecher that uploaded its ratio during the download must
	// not seed for a poll interval first. A huge interval proves
	// the immediate check is what fired.
	goal := SeedGoal{Ratio: 1, ContentBytes: 100}
	reached := WatchSeedGoal(context.Background(), goal,
		func() int64 { return 250 }, time.Hour)
	select {
	case reason := <-reached:
		if reason != SeedGoalRatio {
			t.Fatalf("reason = %q, want ratio", reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("already-met goal did not fire immediately")
	}
}

func TestWatchSeedGoalDurationFires(t *testing.T) {
	goal := SeedGoal{Duration: 40 * time.Millisecond, ContentBytes: 100}
	reached := WatchSeedGoal(context.Background(), goal,
		func() int64 { return 0 }, 5*time.Millisecond)
	select {
	case reason := <-reached:
		if reason != SeedGoalTime {
			t.Fatalf("reason = %q, want time", reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("duration goal never fired")
	}
}

func TestWatchSeedGoalContextCancelClosesWithoutReason(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	goal := SeedGoal{Ratio: 100, ContentBytes: 100}
	reached := WatchSeedGoal(ctx, goal, func() int64 { return 0 }, 5*time.Millisecond)
	cancel()
	select {
	case reason, ok := <-reached:
		if ok {
			t.Fatalf("cancel delivered reason %q", reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("watcher did not stop on cancel")
	}
}

func TestWatchSeedGoalDisabledClosesAtOnce(t *testing.T) {
	reached := WatchSeedGoal(context.Background(), SeedGoal{},
		func() int64 { return 1 << 40 }, time.Millisecond)
	select {
	case reason, ok := <-reached:
		if ok {
			t.Fatalf("disabled goal fired %q", reason)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("disabled goal watcher hung")
	}
}
