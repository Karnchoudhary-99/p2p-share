package swarm

import (
	"context"
	"sync"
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

func TestDownloadProgressBytesExact(t *testing.T) {
	data := fixtureData(1000) // 16 pieces of 64, last piece 40 bytes
	m, src := fixtureManifest(t, data, 64)
	seeder := fixtureNode(t, m, src, nil)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })

	var mu sync.Mutex
	var snaps []Progress
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err := leecher.Download(ctx, []string{serve(t, seeder)}, DownloadOptions{
		OnProgress: func(p Progress) {
			mu.Lock()
			snaps = append(snaps, p)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) != len(m.Pieces) {
		t.Fatalf("progress called %d times, want %d", len(snaps), len(m.Pieces))
	}
	var prev int64
	for i, p := range snaps {
		if p.Total != len(m.Pieces) || p.BytesTotal != int64(len(data)) {
			t.Fatalf("snap %d totals = %d pieces / %d bytes, want %d / %d",
				i, p.Total, p.BytesTotal, len(m.Pieces), len(data))
		}
		if p.BytesHave <= prev {
			t.Fatalf("snap %d BytesHave = %d, not above previous %d", i, p.BytesHave, prev)
		}
		// Each step adds exactly one piece's manifest length:
		// 64, or 40 for the short final piece — never an estimate.
		if step := p.BytesHave - prev; step != 64 && step != 40 {
			t.Fatalf("snap %d step = %d bytes, want a piece length (64 or 40)", i, step)
		}
		prev = p.BytesHave
	}
	last := snaps[len(snaps)-1]
	if !last.Complete() || last.BytesHave != int64(len(data)) || last.Percent() != 100 {
		t.Fatalf("final snapshot = %+v, want complete at %d bytes", last, len(data))
	}
}

func TestDownloadProgressSelectiveBytes(t *testing.T) {
	data := fixtureData(1000)
	m, src := fixtureManifest(t, data, 64)
	seeder := fixtureNode(t, m, src, nil)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })

	var mu sync.Mutex
	var snaps []Progress
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// Want only the first (64 B) and last (40 B) pieces: progress
	// totals must describe that subset, not the whole file.
	err := leecher.Download(ctx, []string{serve(t, seeder)}, DownloadOptions{
		Wanted: []int{0, len(m.Pieces) - 1},
		OnProgress: func(p Progress) {
			mu.Lock()
			snaps = append(snaps, p)
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(snaps) != 2 {
		t.Fatalf("progress called %d times, want 2", len(snaps))
	}
	last := snaps[len(snaps)-1]
	if last.Total != 2 || last.BytesTotal != 104 || last.BytesHave != 104 || !last.Complete() {
		t.Fatalf("final snapshot = %+v, want 2 pieces / 104 of 104 bytes", last)
	}
}

func TestProgressTrackerFirstRateNeedsAWindow(t *testing.T) {
	var tr ProgressTracker
	t0 := time.Unix(1000, 0)
	snap := func(have int64) Progress {
		return Progress{Have: int(have / 16384), Total: 100, BytesHave: have, BytesTotal: 1638400}
	}
	tr.Observe(t0, snap(16384))
	// A second piece 2 ms later is a pipeline burst, not
	// 8 MiB/s: no rate is reported yet.
	if _, _, ok := tr.Observe(t0.Add(2*time.Millisecond), snap(32768)); ok {
		t.Fatal("burst second snapshot reported a rate")
	}
	// By 500 ms, 4 pieces (65536 bytes since the baseline piece)
	// over the window is the honest first rate.
	rate, _, ok := tr.Observe(t0.Add(500*time.Millisecond), snap(81920))
	if !ok {
		t.Fatal("no rate after the measuring window")
	}
	if want := float64(65536) / 0.5; rate != want {
		t.Fatalf("first rate = %v, want window average %v", rate, want)
	}
}
