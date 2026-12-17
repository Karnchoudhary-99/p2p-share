package swarm

import (
	"testing"
	"time"
)

func TestProgressPercent(t *testing.T) {
	cases := []struct {
		p    Progress
		want float64
	}{
		{Progress{Have: 0, Total: 4, BytesHave: 0, BytesTotal: 1000}, 0},
		{Progress{Have: 1, Total: 4, BytesHave: 250, BytesTotal: 1000}, 25},
		// Byte percent, not piece percent: the short last piece
		// makes 3 of 4 pieces more than 75% of the bytes here.
		{Progress{Have: 3, Total: 4, BytesHave: 900, BytesTotal: 1000}, 90},
		{Progress{Have: 4, Total: 4, BytesHave: 1000, BytesTotal: 1000}, 100},
		// Nothing wanted is complete, never NaN.
		{Progress{}, 100},
		// Defensive clamps: a snapshot can never report outside
		// 0-100 however it was assembled.
		{Progress{BytesHave: -5, BytesTotal: 1000}, 0},
		{Progress{BytesHave: 2000, BytesTotal: 1000}, 100},
	}
	for _, c := range cases {
		if got := c.p.Percent(); got != c.want {
			t.Errorf("%+v: Percent() = %v, want %v", c.p, got, c.want)
		}
	}
}

func TestProgressCompleteAndMissing(t *testing.T) {
	if !(Progress{}).Complete() {
		t.Error("empty wanted set should be complete")
	}
	if (Progress{Have: 3, Total: 4}).Complete() {
		t.Error("3/4 pieces reported complete")
	}
	if !(Progress{Have: 4, Total: 4}).Complete() {
		t.Error("4/4 pieces not complete")
	}
	if got := (Progress{BytesHave: 250, BytesTotal: 1000}).BytesMissing(); got != 750 {
		t.Errorf("BytesMissing = %d, want 750", got)
	}
	if got := (Progress{BytesHave: 1200, BytesTotal: 1000}).BytesMissing(); got != 0 {
		t.Errorf("BytesMissing over-complete = %d, want 0", got)
	}
}

func TestProgressTrackerBaselineIgnoresResumedBytes(t *testing.T) {
	var tr ProgressTracker
	t0 := time.Unix(1000, 0)
	// A resume already holding 900 of 1000 bytes: no rate yet,
	// however many bytes that is.
	if _, _, ok := tr.Observe(t0, Progress{Have: 9, Total: 10, BytesHave: 900, BytesTotal: 1000}); ok {
		t.Fatal("first snapshot reported a rate")
	}
	// 50 bytes in the next second is 50 B/s, ETA 1s for the last 50.
	rate, eta, ok := tr.Observe(t0.Add(time.Second), Progress{Have: 9, Total: 10, BytesHave: 950, BytesTotal: 1000})
	if !ok || rate != 50 || eta != time.Second {
		t.Fatalf("rate=%v eta=%v ok=%v, want 50 B/s, 1s, true", rate, eta, ok)
	}
}

func TestProgressTrackerSmoothsBurstsAndStalls(t *testing.T) {
	var tr ProgressTracker
	t0 := time.Unix(1000, 0)
	snap := func(have int64) Progress {
		return Progress{Have: int(have / 100), Total: 100, BytesHave: have, BytesTotal: 10000}
	}
	tr.Observe(t0, snap(0))
	rate, _, _ := tr.Observe(t0.Add(time.Second), snap(100)) // steady 100 B/s
	if rate != 100 {
		t.Fatalf("initial rate = %v, want 100", rate)
	}
	// A 10x burst for one second must not report 1000 B/s: the
	// average moves only part-way toward the burst.
	rate, _, _ = tr.Observe(t0.Add(2*time.Second), snap(1100))
	if rate <= 100 || rate >= 500 {
		t.Fatalf("burst rate = %v, want smoothed between 100 and 500", rate)
	}
	burst := rate
	// A stalled second decays the rate toward zero but not to it.
	rate, eta, ok := tr.Observe(t0.Add(3*time.Second), snap(1100))
	if !ok || rate <= 0 || rate >= burst {
		t.Fatalf("stall rate = %v (was %v), want decayed but positive", rate, burst)
	}
	if eta <= 0 {
		t.Fatalf("stall eta = %v, want positive", eta)
	}
}

func TestProgressTrackerSameInstantAndBackwards(t *testing.T) {
	var tr ProgressTracker
	t0 := time.Unix(1000, 0)
	snap := func(have int64) Progress {
		return Progress{Have: int(have / 100), Total: 10, BytesHave: have, BytesTotal: 1000}
	}
	tr.Observe(t0, snap(0))
	// Two snapshots at the same instant: no rate, and the bytes
	// are not lost — they count in the next interval.
	if _, _, ok := tr.Observe(t0, snap(100)); ok {
		t.Fatal("same-instant snapshot reported a rate")
	}
	rate, _, ok := tr.Observe(t0.Add(2*time.Second), snap(300))
	if !ok || rate != 150 {
		t.Fatalf("rate = %v ok=%v, want 150 (300 bytes over 2s)", rate, ok)
	}
	// A backwards clock must not produce a negative or NaN rate.
	rate, _, _ = tr.Observe(t0.Add(time.Second), snap(400))
	if rate != 150 {
		t.Fatalf("backwards-clock rate = %v, want unchanged 150", rate)
	}
	// Bytes going backwards re-baselines instead of going negative.
	tr.Observe(t0.Add(3*time.Second), snap(50))
	rate, _, ok = tr.Observe(t0.Add(4*time.Second), snap(150))
	if !ok || rate <= 0 {
		t.Fatalf("after re-baseline rate = %v ok=%v, want positive", rate, ok)
	}
}

func TestProgressTrackerComplete(t *testing.T) {
	var tr ProgressTracker
	t0 := time.Unix(1000, 0)
	// Complete on the very first snapshot (everything resumed):
	// ETA zero, ok, no invented speed.
	rate, eta, ok := tr.Observe(t0, Progress{Have: 4, Total: 4, BytesHave: 1000, BytesTotal: 1000})
	if !ok || eta != 0 || rate != 0 {
		t.Fatalf("rate=%v eta=%v ok=%v, want 0, 0, true", rate, eta, ok)
	}
	var tr2 ProgressTracker
	tr2.Observe(t0, Progress{Have: 0, Total: 4, BytesHave: 0, BytesTotal: 1000})
	_, eta, ok = tr2.Observe(t0.Add(time.Second), Progress{Have: 4, Total: 4, BytesHave: 1000, BytesTotal: 1000})
	if !ok || eta != 0 {
		t.Fatalf("final eta=%v ok=%v, want 0, true", eta, ok)
	}
}
