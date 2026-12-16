package swarm

import (
	"context"
	"fmt"
	"math"
	"time"
)

// SeedGoal is a stopping condition for seeding: keep serving until
// the uploaded bytes reach Ratio times the content size, or until
// Duration of seeding has elapsed, whichever comes first. A zero
// Ratio or Duration disables that half; both zero is no goal at
// all, and seeding runs until interrupted, as before.
//
// Ratio is measured against the content size, not against bytes
// downloaded in this process: a pure seeder downloads nothing, so
// uploaded/downloaded would be undefined exactly where a seed goal
// matters most. "Ratio 2" therefore means "upload the content
// twice over", for a seeder and for a leecher that keeps seeding
// after its download alike.
type SeedGoal struct {
	Ratio        float64
	Duration     time.Duration
	ContentBytes int64
}

// SeedGoalReason names which half of a SeedGoal fired.
type SeedGoalReason string

const (
	SeedGoalRatio SeedGoalReason = "ratio"
	SeedGoalTime  SeedGoalReason = "time"
)

// Validate rejects goals that can never mean anything: negative or
// non-finite ratios and negative durations. ContentBytes may be
// zero (an empty file); see Reached for what that means.
func (g SeedGoal) Validate() error {
	if math.IsNaN(g.Ratio) || math.IsInf(g.Ratio, 0) {
		return fmt.Errorf("seed ratio must be a finite number, got %v", g.Ratio)
	}
	if g.Ratio < 0 {
		return fmt.Errorf("seed ratio must not be negative, got %v", g.Ratio)
	}
	if g.Duration < 0 {
		return fmt.Errorf("seed duration must not be negative, got %s", g.Duration)
	}
	if g.ContentBytes < 0 {
		return fmt.Errorf("seed goal content size must not be negative, got %d", g.ContentBytes)
	}
	return nil
}

// Enabled reports whether the goal stops seeding at all.
func (g SeedGoal) Enabled() bool {
	return g.Ratio > 0 || g.Duration > 0
}

// TargetBytes is the upload total at which the ratio half fires,
// rounded up so a fractional target is never declared met early.
// It is 0 when no ratio is set or the content is empty.
func (g SeedGoal) TargetBytes() int64 {
	if g.Ratio <= 0 || g.ContentBytes <= 0 {
		return 0
	}
	target := math.Ceil(g.Ratio * float64(g.ContentBytes))
	if target < 1 {
		target = 1
	}
	if target > float64(math.MaxInt64) {
		return math.MaxInt64
	}
	return int64(target)
}

// RatioFor is the share ratio an upload total represents: uploaded
// content-sized copies. Empty content has no meaningful ratio and
// reports 0.
func (g SeedGoal) RatioFor(uploaded int64) float64 {
	if g.ContentBytes <= 0 || uploaded <= 0 {
		return 0
	}
	return float64(uploaded) / float64(g.ContentBytes)
}

// Reached reports whether seeding may stop after uploading
// uploaded bytes over elapsed seeding time, and which half of the
// goal fired. If both halves are satisfied at the same check the
// ratio is named: it is the half that proves the swarm was served.
//
// A ratio goal on empty content never fires — there is nothing to
// upload, so no upload total can prove anything — and only the
// duration half (or an interrupt) stops such a seeder.
func (g SeedGoal) Reached(uploaded int64, elapsed time.Duration) (SeedGoalReason, bool) {
	if target := g.TargetBytes(); target > 0 && uploaded >= target {
		return SeedGoalRatio, true
	}
	if g.Duration > 0 && elapsed >= g.Duration {
		return SeedGoalTime, true
	}
	return "", false
}

// Remaining is how much more seeding the goal asks for: bytes of
// upload still owed to the ratio half and time still owed to the
// duration half, each 0 when that half is unset or already met.
// With both halves set, whichever reaches 0 first stops seeding;
// Remaining does not predict which that will be.
func (g SeedGoal) Remaining(uploaded int64, elapsed time.Duration) (bytes int64, wait time.Duration) {
	if target := g.TargetBytes(); target > uploaded {
		bytes = target - uploaded
	}
	if g.Duration > elapsed {
		wait = g.Duration - elapsed
	}
	return bytes, wait
}

// WatchSeedGoal polls uploaded until the goal is reached, then
// sends the reason on the returned channel (buffered, exactly one
// value) and returns. If ctx ends first the channel is closed with
// no value, so a caller can tell "goal met" from "stopped some
// other way" with a plain receive. The first check runs
// immediately: a goal already satisfied — a leecher that uploaded
// its ratio during the download, say — fires without waiting a
// poll interval. A non-positive interval polls every 250 ms.
//
// uploaded is a function rather than a Node so the watcher stays
// testable without a live swarm; Node.WatchSeedGoal wires it to
// the node's lifetime upload total.
func WatchSeedGoal(ctx context.Context, goal SeedGoal, uploaded func() int64, interval time.Duration) <-chan SeedGoalReason {
	reached := make(chan SeedGoalReason, 1)
	if !goal.Enabled() {
		close(reached)
		return reached
	}
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	go func() {
		defer close(reached)
		start := time.Now()
		check := func() bool {
			reason, ok := goal.Reached(uploaded(), time.Since(start))
			if ok {
				reached <- reason
			}
			return ok
		}
		if check() {
			return
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if check() {
					return
				}
			}
		}
	}()
	return reached
}

// WatchSeedGoal watches this node's lifetime uploaded total
// against goal. Lifetime, not since-the-call: bytes uploaded
// while downloading count toward a leecher's ratio, exactly as
// they count for the swarm.
func (n *Node) WatchSeedGoal(ctx context.Context, goal SeedGoal, interval time.Duration) <-chan SeedGoalReason {
	if goal.ContentBytes == 0 {
		goal.ContentBytes = n.m.Size
	}
	return WatchSeedGoal(ctx, goal, func() int64 { return n.Stats().Uploaded }, interval)
}

// InterestedPeers counts connected peers that have announced
// interest in pieces this node holds. It is the drain condition
// for a seed goal: when the goal fires, peers still downloading
// from us are let finish (briefly) instead of being cut
// mid-transfer, while uninterested peers — fellow seeders — never
// hold shutdown open.
func (n *Node) InterestedPeers() int {
	count := 0
	for _, peer := range n.Stats().Peers {
		if peer.Interested {
			count++
		}
	}
	return count
}
