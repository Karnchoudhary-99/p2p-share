package main

import (
	"fmt"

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
