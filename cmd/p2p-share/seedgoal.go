package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"math"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/swarm"
	"github.com/Karnchoudhary-99/p2p-share/internal/tracker"
)

// seedGoalFlags are the -until-ratio / -seed-time pair shared by
// `seed` (stop when the goal is met) and `get -seed-after` (keep
// seeding after the download until the goal is met). Zero values
// mean no goal: seed until Ctrl-C, as before.
type seedGoalFlags struct {
	ratio    *float64
	duration *time.Duration
}

func registerSeedGoalFlags(fs *flag.FlagSet) *seedGoalFlags {
	return &seedGoalFlags{
		ratio: fs.Float64("until-ratio", 0,
			"stop seeding after uploading this many copies of the content, e.g. 2 or 0.5 (default: no ratio goal)"),
		duration: fs.Duration("seed-time", 0,
			"stop seeding after this long, e.g. 30m or 2h (default: no time goal)"),
	}
}

// set reports whether either goal flag was given a non-zero value.
func (f *seedGoalFlags) set() bool {
	return *f.ratio != 0 || *f.duration != 0
}

// check validates the flag values alone, before any file or network
// work, so a typo'd goal fails fast instead of after an import or a
// download. Errors name the flag the user actually typed.
func (f *seedGoalFlags) check() error {
	if math.IsNaN(*f.ratio) || math.IsInf(*f.ratio, 0) {
		return fmt.Errorf("-until-ratio must be a finite number, got %v", *f.ratio)
	}
	if *f.ratio < 0 {
		return fmt.Errorf("-until-ratio must not be negative, got %v", *f.ratio)
	}
	if *f.duration < 0 {
		return fmt.Errorf("-seed-time must not be negative, got %s", *f.duration)
	}
	return nil
}

// goal binds the flags to a content size: the ratio half uploads
// ratio copies of contentBytes. For a selective download the caller
// passes the selected bytes, so the ratio is against what was
// actually fetched and held.
func (f *seedGoalFlags) goal(contentBytes int64) swarm.SeedGoal {
	return swarm.SeedGoal{
		Ratio:        *f.ratio,
		Duration:     *f.duration,
		ContentBytes: contentBytes,
	}
}

// describeSeedGoal renders a goal for the seeding banner, naming
// the byte target the ratio implies so the stopping point is never
// a surprise. Empty content gets an honest note: its ratio half
// can never fire.
func describeSeedGoal(goal swarm.SeedGoal) string {
	var parts []string
	if goal.Ratio > 0 {
		if goal.ContentBytes > 0 {
			parts = append(parts, fmt.Sprintf("ratio %.2f (upload %s)",
				goal.Ratio, humanBytes(goal.TargetBytes())))
		} else {
			parts = append(parts, fmt.Sprintf("ratio %.2f (empty content: ratio cannot fire)", goal.Ratio))
		}
	}
	if goal.Duration > 0 {
		parts = append(parts, goal.Duration.String())
	}
	switch len(parts) {
	case 0:
		return "until interrupted"
	case 1:
		return "until " + parts[0]
	default:
		return "until " + strings.Join(parts, " or ") + ", whichever comes first"
	}
}

// startSeedGoal derives a serving context that ends when the goal
// is met, and a channel that then holds the reason. The reason is
// delivered before the context is cancelled, so after Serve returns
// the caller can always read why seeding stopped. With no goal the
// parent context passes through and the channel stays empty.
func startSeedGoal(ctx context.Context, node *swarm.Node, goal swarm.SeedGoal) (context.Context, <-chan swarm.SeedGoalReason, context.CancelFunc) {
	reason := make(chan swarm.SeedGoalReason, 1)
	if !goal.Enabled() {
		return ctx, reason, func() {}
	}
	serveCtx, cancel := context.WithCancel(ctx)
	reached := node.WatchSeedGoal(serveCtx, goal, 100*time.Millisecond)
	go func() {
		if r, ok := <-reached; ok {
			reason <- r
			cancel()
		}
	}()
	return serveCtx, reason, cancel
}

// seedGoalStopped reads the reason startSeedGoal delivered, if any,
// without blocking. Call it after serving has returned.
func seedGoalStopped(reason <-chan swarm.SeedGoalReason) (swarm.SeedGoalReason, bool) {
	select {
	case r := <-reason:
		return r, true
	default:
		return "", false
	}
}

// ratioSuffix renders " (ratio 0.42)" for status lines when the
// content size makes a ratio meaningful, and "" otherwise.
func ratioSuffix(goal swarm.SeedGoal, uploaded int64) string {
	if goal.ContentBytes <= 0 {
		return ""
	}
	if goal.Ratio > 0 {
		return fmt.Sprintf(" (ratio %.2f of %.2f)", goal.RatioFor(uploaded), goal.Ratio)
	}
	return fmt.Sprintf(" (ratio %.2f)", goal.RatioFor(uploaded))
}

// seedDrainTimeout caps how long a reached seed goal waits for
// interested peers to finish before disconnecting them anyway.
// The goal is a stopping rule, not a promise to complete every
// leecher: the drain exists so a peer a few pieces from done is
// not cut mid-transfer, and so the last pieces sent are read
// before the socket closes.
const seedDrainTimeout = 30 * time.Second

// drainInterestedPeers waits, up to timeout, for peers still
// downloading from node to finish and disconnect. Callers close
// the listener and withdraw tracker/DHT announces first, so no new
// peer joins during the drain; uninterested peers never block it.
func drainInterestedPeers(out io.Writer, node *swarm.Node, timeout time.Duration) {
	interested := node.InterestedPeers()
	if interested == 0 {
		return
	}
	fmt.Fprintf(out, "letting %d interested peer(s) finish (up to %s)\n", interested, timeout)
	deadline := time.Now().Add(timeout)
	for node.InterestedPeers() > 0 {
		if time.Now().After(deadline) {
			fmt.Fprintf(out, "drain timed out with %d interested peer(s) still connected\n",
				node.InterestedPeers())
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// seedAfterDownload is the seeding phase of `get -seed-after`: the
// download is assembled, and instead of exiting — taking every
// piece it just fetched out of the swarm — the node keeps serving
// them until the seed goal is met or Ctrl-C. It announces to the
// same trackers and DHT the download discovered through, and
// reconnects to the peers it downloaded from (plus any peer
// exchange taught it), so the swarm can find it and it can
// introduce new leechers to the rest. The listener itself is
// already serving (it ran during the download); this phase only
// adds discovery, outbound connections and the stopping rule.
//
// Uploads from the download phase count toward the ratio: they
// served the swarm exactly as seeding-phase uploads do, so a
// leecher that already uploaded its goal stops at once.
func seedAfterDownload(ctx, serveCtx context.Context, out io.Writer, node *swarm.Node, ln net.Listener, announceAddr string, peers, trackers, dhtBoot []string, dhtKnown string, goal swarm.SeedGoal) error {
	m := node.Manifest()
	goalCtx, goalReason, cancelGoal := startSeedGoal(ctx, node, goal)
	defer cancelGoal()
	s := node.Stats()
	fmt.Fprintf(out, "seeding %s on %s — %s (uploaded %s%s so far)\n",
		m.Name, ln.Addr(), describeSeedGoal(goal), humanBytes(s.Uploaded), ratioSuffix(goal, s.Uploaded))
	var finishes []func()
	for _, trackerURL := range trackers {
		client, err := tracker.NewClient(trackerURL)
		if err != nil {
			fmt.Fprintf(out, "tracker announce skipped for %s: %v (seeding continues)\n", trackerURL, err)
			continue
		}
		finishes = append(finishes, startAnnouncing(goalCtx, out, client, m.RootHash, announceAddr))
	}
	if len(dhtBoot) > 0 || dhtKnown != "" {
		if _, portStr, err := net.SplitHostPort(announceAddr); err == nil {
			if tcpPort, err := strconv.Atoi(portStr); err == nil {
				finishes = append(finishes, startDHTAnnouncing(goalCtx, out, ":0", dhtBoot, dhtKnown, m.RootHash, tcpPort))
			}
		}
	}
	for _, peerAddr := range peers {
		if peerAddr == announceAddr {
			continue
		}
		go connectSeedPeer(goalCtx, serveCtx, out, node, peerAddr)
	}
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-goalCtx.Done():
				return
			case <-ticker.C:
				st := node.Stats()
				fmt.Fprintf(out, "peers %d, uploaded %s%s, downloaded %s\n",
					len(st.Peers), humanBytes(st.Uploaded), ratioSuffix(goal, st.Uploaded), humanBytes(st.Downloaded))
			}
		}
	}()
	<-goalCtx.Done()
	reason, goalMet := seedGoalStopped(goalReason)
	if goalMet {
		// No new peers from here: close the listener and
		// withdraw announces before draining, so the drain
		// only ever shrinks.
		ln.Close()
	}
	for _, finish := range finishes {
		finish()
	}
	if goalMet {
		drainInterestedPeers(out, node, seedDrainTimeout)
	}
	s = node.Stats()
	if goalMet {
		fmt.Fprintf(out, "seed goal reached (%s): uploaded %s%s, downloaded %s\n",
			reason, humanBytes(s.Uploaded), ratioSuffix(goal, s.Uploaded), humanBytes(s.Downloaded))
	} else {
		fmt.Fprintf(out, "stopped seeding: uploaded %s%s, downloaded %s\n",
			humanBytes(s.Uploaded), ratioSuffix(goal, s.Uploaded), humanBytes(s.Downloaded))
	}
	return nil
}
