package swarm

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestRateLimiterBurstIsImmediate(t *testing.T) {
	l := newRateLimiter(2000, 2000)
	start := time.Now()
	if err := l.wait(context.Background(), 2000); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 100*time.Millisecond {
		t.Fatalf("burst wait took %s, want immediate", elapsed)
	}
	if _, waits, _ := l.snapshot(); waits != 0 {
		t.Fatalf("waits = %d, want 0 inside the burst", waits)
	}
}

func TestRateLimiterPacesAfterBurst(t *testing.T) {
	l := newRateLimiter(2000, 2000) // 2000 B/s
	if err := l.wait(context.Background(), 2000); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if err := l.wait(context.Background(), 1000); err != nil {
		t.Fatal(err)
	}
	elapsed := time.Since(start)
	// 1000 bytes at 2000 B/s is half a second of pacing.
	if elapsed < 400*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("paced wait took %s, want ~500ms", elapsed)
	}
	rate, waits, total := l.snapshot()
	if rate != 2000 || waits != 1 || total < 400*time.Millisecond {
		t.Fatalf("snapshot = rate %d waits %d total %s", rate, waits, total)
	}
}

func TestRateLimiterOversizeReservationWaitsForDeficit(t *testing.T) {
	// A piece bigger than the burst is served whole, after waiting
	// for the part the burst could not cover.
	l := newRateLimiter(10000, 10000)
	start := time.Now()
	if err := l.wait(context.Background(), 15000); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 400*time.Millisecond {
		t.Fatalf("oversize wait took %s, want ~500ms for the 5000-byte deficit", elapsed)
	}
}

func TestRateLimiterCancelRefundsReservation(t *testing.T) {
	l := newRateLimiter(2000, 2000)
	if err := l.wait(context.Background(), 2000); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := l.wait(ctx, 2000); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("wait err = %v, want deadline exceeded", err)
	}
	// The cancelled 2000-byte reservation must not leave debt: a
	// small wait now paces only for itself (~50ms), not ~1s.
	start := time.Now()
	if err := l.wait(context.Background(), 100); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed > 400*time.Millisecond {
		t.Fatalf("wait after cancel took %s; cancelled reservation left debt", elapsed)
	}
}

func TestRateLimiterConcurrentWaitersShareTheRate(t *testing.T) {
	l := newRateLimiter(4000, 4000)
	if err := l.wait(context.Background(), 4000); err != nil {
		t.Fatal(err)
	}
	// Four concurrent 1000-byte reservations: the last one out is
	// behind 4000 bytes of debt, so the batch takes ~1s in total,
	// not ~250ms each in parallel.
	var wg sync.WaitGroup
	start := time.Now()
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := l.wait(context.Background(), 1000); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if elapsed := time.Since(start); elapsed < 800*time.Millisecond {
		t.Fatalf("concurrent waits finished in %s; rate not shared", elapsed)
	}
}

func TestRateLimiterUnlimited(t *testing.T) {
	if l := newRateLimiter(0, 0); l != nil {
		t.Fatalf("zero rate limiter = %v, want nil (unlimited)", l)
	}
	var l *rateLimiter
	if err := l.wait(context.Background(), 1<<30); err != nil {
		t.Fatal(err)
	}
	if rate, waits, total := l.snapshot(); rate != 0 || waits != 0 || total != 0 {
		t.Fatalf("nil snapshot = %d/%d/%s, want zeros", rate, waits, total)
	}
}
