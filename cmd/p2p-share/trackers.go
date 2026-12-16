package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/Karnchoudhary-99/p2p-share/internal/tracker"
)

// normalizeTrackers validates tracker URLs given on the command
// line and returns them in canonical form (the tracker's own
// BaseURL: trailing slash and /announce trimmed), duplicates
// removed, first occurrence wins. A typo'd flag must fail fast,
// before any download or seeding starts, rather than silently
// announce nowhere. URLs that differ only in spelling —
// "http://host:6969", "http://host:6969/" and
// "http://host:6969/announce" — are one tracker and collapse.
func normalizeTrackers(urls []string) ([]string, error) {
	seen := make(map[string]bool, len(urls))
	out := make([]string, 0, len(urls))
	for _, raw := range urls {
		client, err := tracker.NewClient(raw)
		if err != nil {
			return nil, fmt.Errorf("-tracker: %w", err)
		}
		if seen[client.BaseURL] {
			continue
		}
		seen[client.BaseURL] = true
		out = append(out, client.BaseURL)
	}
	return out, nil
}

// dedupeTrackers is normalizeTrackers for untrusted lists (magnet
// hints): valid URLs canonicalise and collapse as above, but an
// invalid hint is kept verbatim instead of failing the whole
// list — discovery reports it per tracker and still uses the
// trackers that do answer. Empty entries are dropped.
func dedupeTrackers(urls []string) []string {
	seen := make(map[string]bool, len(urls))
	out := make([]string, 0, len(urls))
	for _, raw := range urls {
		if raw == "" {
			continue
		}
		key := raw
		if client, err := tracker.NewClient(raw); err == nil {
			key = client.BaseURL
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, key)
	}
	return out
}

// discoverFromTrackers asks every tracker, not just the first
// that answers: seeders split across trackers (one announced to
// A, another to B) are all found, and the peer lists merge with
// duplicates removed. Queries run in parallel so one dead
// tracker costs its timeout alongside the others, not in front
// of them. A tracker that fails is reported and skipped; the
// call only errors when every tracker failed, naming each.
func discoverFromTrackers(out io.Writer, trackers []string, rootHash string) ([]string, error) {
	trackers = dedupeTrackers(trackers)
	type result struct {
		peers []string
		err   error
	}
	results := make([]result, len(trackers))
	var wg sync.WaitGroup
	for i, tr := range trackers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			peers, err := discoverPeers(tr, rootHash)
			results[i] = result{peers, err}
		}()
	}
	wg.Wait()
	var peers []string
	var failures []error
	for i, r := range results {
		if r.err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", trackers[i], r.err))
			continue
		}
		peers = mergePeers(peers, r.peers)
	}
	if len(failures) == len(trackers) && len(trackers) > 0 {
		return nil, fmt.Errorf("all %d tracker(s) failed: %w", len(trackers), errors.Join(failures...))
	}
	for _, err := range failures {
		fmt.Fprintf(out, "tracker %v (continuing with the others)\n", err)
	}
	return peers, nil
}

// startAnnouncingAll announces addr to every tracker in the list
// and returns one finish function that withdraws from all of
// them. Each tracker refreshes on its own interval and fails on
// its own: one tracker being down never stops the announce to
// the others, let alone the seeding. An unparseable URL (only
// possible from a magnet hint — command-line trackers are
// validated by normalizeTrackers) is reported and skipped.
func startAnnouncingAll(ctx context.Context, out io.Writer, trackers []string, rootHash, addr string) func() {
	var finishes []func()
	for _, trackerURL := range dedupeTrackers(trackers) {
		client, err := tracker.NewClient(trackerURL)
		if err != nil {
			fmt.Fprintf(out, "tracker announce skipped for %s: %v (seeding continues)\n", trackerURL, err)
			continue
		}
		finishes = append(finishes, startAnnouncing(ctx, out, client, rootHash, addr))
	}
	return func() {
		for _, finish := range finishes {
			finish()
		}
	}
}
