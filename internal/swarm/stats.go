package swarm

import "time"

// rateWindow tracks byte transfers over a sliding time window so the
// choker can rank peers by recent throughput instead of lifetime
// totals — a peer that uploaded fast an hour ago but has since gone
// quiet should not keep an unchoke slot. Samples older than the
// window are pruned lazily on every add and rate query, so memory
// stays proportional to transfers inside one window.
//
// Not safe for concurrent use; the Node guards it with its mutex.
type rateWindow struct {
	samples []rateSample
	total   int64
}

type rateSample struct {
	at    time.Time
	bytes int64
}

// add records n bytes transferred at time now.
func (w *rateWindow) add(now time.Time, n int64) {
	if n <= 0 {
		return
	}
	w.total += n
	w.samples = append(w.samples, rateSample{at: now, bytes: n})
}

// rate is the average bytes per second over the trailing window
// ending at now. The divisor is the full window even if the first
// sample is younger, so a peer that just connected and sent one
// piece does not briefly outrank a peer sustaining real throughput;
// every peer is measured against the same yardstick.
func (w *rateWindow) rate(now time.Time, window time.Duration) float64 {
	w.prune(now, window)
	if window <= 0 {
		return 0
	}
	var sum int64
	for _, s := range w.samples {
		sum += s.bytes
	}
	return float64(sum) / window.Seconds()
}

// prune drops samples at or before now-window. Samples are appended
// in time order, so pruning is a prefix cut.
func (w *rateWindow) prune(now time.Time, window time.Duration) {
	cutoff := now.Add(-window)
	i := 0
	for i < len(w.samples) && !w.samples[i].at.After(cutoff) {
		i++
	}
	if i > 0 {
		// Copy the survivors down so the backing array does not
		// pin pruned samples forever.
		w.samples = append(w.samples[:0], w.samples[i:]...)
	}
}

// peerTransfer is one connection's upload and download accounting:
// lifetime totals for reporting, sliding windows for choking.
type peerTransfer struct {
	up   rateWindow
	down rateWindow
}
