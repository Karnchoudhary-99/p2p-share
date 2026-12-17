package main

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/swarm"
)

// progressInterval throttles progress redraws. A fast swarm can
// land hundreds of small pieces a second; redrawing the line for
// every one wastes terminal I/O and, when output is redirected to
// a file or pipe, bloats the log with carriage-return lines
// nobody will read. The first and final snapshots always print.
const progressInterval = 200 * time.Millisecond

// progressReporter renders download progress as one carriage-
// return line: pieces, byte percent, bytes held of wanted, the
// smoothed speed and the ETA at that speed. Safe for concurrent
// use — OnProgress fires from peer and web-seed goroutines.
type progressReporter struct {
	out     io.Writer
	quiet   bool
	now     func() time.Time
	mu      sync.Mutex
	tracker swarm.ProgressTracker
	printed bool
	lastAt  time.Time
	lastLen int
}

func newProgressReporter(out io.Writer, quiet bool) *progressReporter {
	return &progressReporter{out: out, quiet: quiet, now: time.Now}
}

// report records one snapshot and redraws the line, subject to
// the throttle. The tracker observes every snapshot even when
// the redraw is throttled or quiet, so the speed stays honest.
func (r *progressReporter) report(p swarm.Progress) {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	rate, eta, ok := r.tracker.Observe(now, p)
	if r.quiet {
		return
	}
	if r.printed && !p.Complete() && now.Sub(r.lastAt) < progressInterval {
		return
	}
	line := formatProgress(p, rate, eta, ok)
	// Pad over the previous line's tail: a shorter redraw (the
	// ETA shrinking from 1h02m to 59m, say) must not leave stale
	// characters behind on the terminal.
	pad := ""
	if r.lastLen > len(line) {
		pad = strings.Repeat(" ", r.lastLen-len(line))
	}
	fmt.Fprintf(r.out, "\r%s%s", line, pad)
	r.printed = true
	r.lastAt = now
	r.lastLen = len(line)
}

// formatProgress renders one progress line. An unknown rate or
// ETA (too early to measure) renders as "--", never as a
// fabricated zero.
func formatProgress(p swarm.Progress, rate float64, eta time.Duration, ok bool) string {
	speed, etaText := "--/s", "--"
	if ok {
		speed = humanBytes(int64(rate)) + "/s"
		etaText = humanETA(eta)
	}
	return fmt.Sprintf("%d/%d pieces (%.1f%%, %s/%s) %s ETA %s",
		p.Have, p.Total, p.Percent(),
		humanBytes(p.BytesHave), humanBytes(p.BytesTotal),
		speed, etaText)
}

// humanETA renders an ETA compactly: seconds under a minute,
// minutes+seconds under an hour, hours+minutes above that. A
// sub-second ETA on an incomplete download is "<1s", not "0s" —
// zero means done.
func humanETA(d time.Duration) string {
	if d <= 0 {
		return "0s"
	}
	if d < time.Second {
		return "<1s"
	}
	// Round first, then choose the unit: 59.6s is "1m00s", never
	// "60s", and 59m40s is "1h00m", never "60m00s".
	if d < time.Hour {
		total := int(d.Round(time.Second) / time.Second)
		if total < 60 {
			return fmt.Sprintf("%ds", total)
		}
		if total < 3600 {
			return fmt.Sprintf("%dm%02ds", total/60, total%60)
		}
	}
	total := int(d.Round(time.Minute) / time.Minute)
	return fmt.Sprintf("%dh%02dm", total/60, total%60)
}

// finish ends the progress line with a newline if one was ever
// printed, so the summary that follows starts on its own line.
// Quiet (or a download that reported nothing) prints nothing —
// no stray blank line in scripted output.
func (r *progressReporter) finish() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.printed && !r.quiet {
		fmt.Fprintln(r.out)
		r.printed = false
	}
}
