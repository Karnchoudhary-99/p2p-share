package swarm

import (
	"math"
	"sync"
	"time"
)

// Progress is a snapshot of one Download's wanted set: how many
// wanted pieces are held, and how many wanted bytes that is. Bytes
// are counted from the manifest's per-piece lengths, so the short
// final piece and a selective download's subset both report exact
// byte counts rather than pieces-times-piece-size estimates.
type Progress struct {
	// Have and Total are wanted piece counts.
	Have  int
	Total int
	// BytesHave and BytesTotal are the same counts in bytes.
	BytesHave  int64
	BytesTotal int64
}

// Percent is byte progress toward the wanted set, 0-100. An empty
// wanted set (nothing to fetch) is 100, not a division by zero.
func (p Progress) Percent() float64 {
	if p.BytesTotal <= 0 {
		return 100
	}
	pct := float64(p.BytesHave) * 100 / float64(p.BytesTotal)
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}

// Complete reports whether every wanted piece is held.
func (p Progress) Complete() bool { return p.Have >= p.Total }

// BytesMissing is how many wanted bytes are still to fetch.
func (p Progress) BytesMissing() int64 {
	if missing := p.BytesTotal - p.BytesHave; missing > 0 {
		return missing
	}
	return 0
}

// progressTau is the time constant of the tracker's rate average:
// a burst or a stall moves the reported speed over roughly this
// long instead of instantly, so the ETA does not swing wildly
// between pieces.
const progressTau = 5 * time.Second

// ProgressTracker turns a stream of Progress snapshots into a
// smoothed download rate and an ETA. It is safe for concurrent
// use: OnProgress fires from peer and web-seed goroutines.
//
// The first snapshot only sets the baseline. Pieces a resumed
// download already held are not speed, and counting them would
// report a fantasy rate (and a near-zero ETA) for the first
// seconds of every resume.
type ProgressTracker struct {
	mu        sync.Mutex
	started   bool
	last      time.Time
	lastBytes int64
	rate      float64 // bytes per second, exponentially smoothed
	hasRate   bool
}

// Observe records one snapshot taken at now and returns the
// smoothed rate in bytes/second and the ETA at that rate. ok is
// false until a rate exists (fewer than two snapshots separated
// in time with bytes between them); a complete snapshot always
// reports ok with a zero ETA. Callers render ok=false as
// "unknown", never as zero speed.
func (t *ProgressTracker) Observe(now time.Time, p Progress) (rate float64, eta time.Duration, ok bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.started {
		t.started = true
		t.last = now
		t.lastBytes = p.BytesHave
		if p.Complete() {
			return 0, 0, true
		}
		return 0, 0, false
	}
	dt := now.Sub(t.last)
	delta := p.BytesHave - t.lastBytes
	switch {
	case delta < 0:
		// Bytes went backwards (a fresh wanted set reusing the
		// tracker): re-baseline rather than report negative speed.
		t.last = now
		t.lastBytes = p.BytesHave
	case dt > 0:
		inst := float64(delta) / dt.Seconds()
		if !t.hasRate {
			t.rate = inst
			t.hasRate = true
		} else {
			alpha := 1 - math.Exp(-dt.Seconds()/progressTau.Seconds())
			t.rate += alpha * (inst - t.rate)
		}
		t.last = now
		t.lastBytes = p.BytesHave
	default:
		// Same instant (or a backwards clock): keep the old
		// baseline so these bytes count toward the next
		// interval instead of being lost.
	}
	if p.Complete() {
		return t.rate, 0, true
	}
	if !t.hasRate || t.rate <= 0 {
		return t.rate, 0, false
	}
	eta = time.Duration(float64(p.BytesMissing()) / t.rate * float64(time.Second))
	return t.rate, eta, true
}
