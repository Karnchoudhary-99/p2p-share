package swarm

import (
	"testing"
	"time"
)

func TestRateWindowAveragesOverWindow(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	var w rateWindow
	w.add(base, 1000)
	w.add(base.Add(5*time.Second), 1000)

	// 2000 bytes over a 20s window = 100 B/s, even though both
	// samples landed in the first 5 seconds.
	if got := w.rate(base.Add(5*time.Second), 20*time.Second); got != 100 {
		t.Fatalf("rate = %v, want 100", got)
	}
	if w.total != 2000 {
		t.Fatalf("total = %d, want 2000", w.total)
	}
}

func TestRateWindowPrunesOldSamples(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	var w rateWindow
	w.add(base, 2000)
	w.add(base.Add(15*time.Second), 1000)

	// At base+20s with a 20s window the first sample sits exactly on
	// the cutoff and no longer counts; the second still does.
	if got := w.rate(base.Add(20*time.Second), 20*time.Second); got != 50 {
		t.Fatalf("rate = %v, want 50", got)
	}
	// Long after everything, the rate decays to zero but the
	// lifetime total is kept for reporting.
	if got := w.rate(base.Add(time.Hour), 20*time.Second); got != 0 {
		t.Fatalf("rate after silence = %v, want 0", got)
	}
	if w.total != 3000 {
		t.Fatalf("total = %d, want 3000", w.total)
	}
	if len(w.samples) != 0 {
		t.Fatalf("samples not pruned: %d left", len(w.samples))
	}
}

func TestRateWindowIgnoresNonPositiveAdds(t *testing.T) {
	base := time.Unix(1_700_000_000, 0)
	var w rateWindow
	w.add(base, 0)
	w.add(base, -5)
	if w.total != 0 || len(w.samples) != 0 {
		t.Fatalf("non-positive adds recorded: total=%d samples=%d", w.total, len(w.samples))
	}
	if got := w.rate(base, 20*time.Second); got != 0 {
		t.Fatalf("empty rate = %v, want 0", got)
	}
}
