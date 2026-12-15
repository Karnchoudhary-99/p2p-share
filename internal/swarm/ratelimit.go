package swarm

import (
	"context"
	"sync"
	"time"
)

// rateLimiter is a token bucket capping one direction of transfer
// (upload or download) at a sustained bytes-per-second rate. The
// bucket starts full, so a fresh node may burst up to the burst
// size immediately; after that, transfers pace out at the rate.
//
// Reservations may drive the bucket negative (debt): a piece larger
// than the burst is not rejected or split, it waits for the deficit
// to refill and later transfers wait behind it. Reserving under the
// mutex before sleeping keeps concurrent waiters in reservation
// order — no waiter can jump the queue by waking first, because its
// wait was computed from the debt ahead of it.
//
// A nil limiter, or a non-positive rate, means unlimited.
type rateLimiter struct {
	mu     sync.Mutex
	rate   float64 // bytes per second
	burst  float64 // bucket capacity in bytes
	tokens float64
	last   time.Time
	now    func() time.Time

	waits     int64         // reservations that had to sleep
	waitTotal time.Duration // total scheduled sleep across waits
}

// newRateLimiter builds a limiter for rate bytes/sec with the given
// burst capacity. Burst is raised to at least one second of rate so
// a tiny burst cannot make the bucket refill in useless crumbs.
func newRateLimiter(rate, burst int64) *rateLimiter {
	if rate <= 0 {
		return nil
	}
	if burst < rate {
		burst = rate
	}
	return &rateLimiter{
		rate:   float64(rate),
		burst:  float64(burst),
		tokens: float64(burst),
		last:   time.Now(),
		now:    time.Now,
	}
}

// wait reserves n bytes and sleeps until the bucket can pay for
// them. It returns ctx.Err() if the context ends first; the
// reservation is then refunded so a cancelled transfer does not
// leave debt behind for the next one.
func (l *rateLimiter) wait(ctx context.Context, n int) error {
	if l == nil || n <= 0 {
		return nil
	}
	l.mu.Lock()
	now := l.now()
	l.refillLocked(now)
	l.tokens -= float64(n)
	var delay time.Duration
	if l.tokens < 0 {
		delay = time.Duration(-l.tokens / l.rate * float64(time.Second))
		l.waits++
		l.waitTotal += delay
	}
	l.mu.Unlock()
	if delay <= 0 {
		return nil
	}
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		l.mu.Lock()
		l.refillLocked(l.now())
		l.tokens += float64(n)
		if l.tokens > l.burst {
			l.tokens = l.burst
		}
		l.mu.Unlock()
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// refillLocked credits tokens earned since the last refill, capped
// at the burst size. Debt (negative tokens) is paid down first.
func (l *rateLimiter) refillLocked(now time.Time) {
	if !now.After(l.last) {
		return
	}
	l.tokens += now.Sub(l.last).Seconds() * l.rate
	if l.tokens > l.burst {
		l.tokens = l.burst
	}
	l.last = now
}

// snapshot reports the configured rate and the throttling so far:
// how many reservations slept, and their total scheduled sleep.
func (l *rateLimiter) snapshot() (rate int64, waits int64, waitTotal time.Duration) {
	if l == nil {
		return 0, 0, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return int64(l.rate), l.waits, l.waitTotal
}
