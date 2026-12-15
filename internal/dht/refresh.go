package dht

import (
	"context"
	"crypto/rand"
	"fmt"
	"sync"
	"time"
)

// Routing-table refresh: the maintenance a long-lived node owes
// its table. Without it, contacts learned at bootstrap age in
// place — dead nodes keep being handed to lookups (each paying a
// query timeout), buckets far from the node's own ID never fill,
// and a restarted node that loaded saved contacts has no way to
// tell which of them still exist.
//
// Refresh does the two classic Kademlia jobs:
//   - ping every contact not heard from within maxAge, evicting
//     the silent and replacing any whose address now answers
//     under a different ID (the address was reused);
//   - run a lookup toward a random ID in a few buckets that hold
//     no fresh contact, so the far corners of the table keep
//     being explored instead of only the neighbourhood the node
//     happened to bootstrap into.
//
// Fresh contacts are never pinged, so on a busy node refresh is
// nearly free; on an idle one it is a handful of datagrams.

const (
	// DefaultRefreshAge is how long a contact may go unheard-from
	// before refresh pings it. It matches the peer-store TTL:
	// anything older than that is already too old to hand out as
	// a swarm peer, so it is too old to trust as a route either.
	DefaultRefreshAge = DefaultPeerTTL

	// refreshPingParallel bounds concurrent refresh pings, so a
	// table full of stale contacts is checked in seconds without
	// bursting hundreds of datagrams at once.
	refreshPingParallel = 8

	// refreshBucketLookups bounds the random-bucket lookups per
	// refresh. A new node's table has ~256 stale buckets; four
	// lookups per refresh fills it over successive refreshes
	// instead of in one burst.
	refreshBucketLookups = 4
)

// RefreshStats reports what one Refresh did, for logs and tests.
type RefreshStats struct {
	Checked  int // stale contacts pinged
	Alive    int // answered under the expected ID
	Removed  int // silent, evicted
	Replaced int // answered under a different ID; old contact evicted
	Buckets  int // stale buckets given a random-target lookup
}

// RandomBucketID returns a random ID that falls in bucket of
// self's routing table: it shares self's prefix before the
// bucket's bit, flips that bit, and randomises every bit after
// it. A lookup toward such an ID is answered by the nodes that
// belong in that bucket, which is what bucket refresh wants.
func RandomBucketID(self ID, bucket int) (ID, error) {
	if bucket < 0 || bucket >= IDSize*8 {
		return ID{}, fmt.Errorf("bucket %d out of range 0-%d", bucket, IDSize*8-1)
	}
	var id ID
	if _, err := rand.Read(id[:]); err != nil {
		return ID{}, fmt.Errorf("random bucket ID: %w", err)
	}
	// Keep self's bits before the bucket bit, flip the bucket
	// bit itself, keep the random bits after it.
	for bit := 0; bit < bucket; bit++ {
		setBit(&id, bit, bitAt(self, bit))
	}
	setBit(&id, bucket, !bitAt(self, bucket))
	return id, nil
}

func bitAt(id ID, bit int) bool {
	return id[bit/8]&(1<<uint(7-bit%8)) != 0
}

func setBit(id *ID, bit int, v bool) {
	if v {
		id[bit/8] |= 1 << uint(7-bit%8)
	} else {
		id[bit/8] &^= 1 << uint(7-bit%8)
	}
}

// Refresh pings stale contacts and explores stale buckets, as
// described above. maxAge <= 0 means DefaultRefreshAge. A
// cancelled context stops refresh between steps and returns the
// stats gathered so far with ctx.Err(); individual ping or
// lookup failures are the expected case (dead nodes), never
// errors. Refresh on an empty table is a no-op.
func (n *Node) Refresh(ctx context.Context, maxAge time.Duration) (RefreshStats, error) {
	if maxAge <= 0 {
		maxAge = DefaultRefreshAge
	}
	cutoff := time.Now().Add(-maxAge)
	var stats RefreshStats

	stale := n.routing.Stale(cutoff)
	stats.Checked = len(stale)
	type outcome struct {
		contact  Contact
		alive    bool
		replaced bool
	}
	outcomes := make(chan outcome, len(stale))
	sem := make(chan struct{}, refreshPingParallel)
	var wg sync.WaitGroup
	for _, c := range stale {
		wg.Add(1)
		go func(c Contact) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				outcomes <- outcome{contact: c}
				return
			}
			got, err := n.Ping(ctx, c.Addr)
			switch {
			case err != nil:
				outcomes <- outcome{contact: c}
			case got.ID != c.ID:
				// The address answers, but as a different node:
				// Ping already learned the new ID; the old
				// contact is a ghost and must go.
				outcomes <- outcome{contact: c, replaced: true}
			default:
				outcomes <- outcome{contact: c, alive: true}
			}
		}(c)
	}
	wg.Wait()
	close(outcomes)
	for o := range outcomes {
		switch {
		case o.alive:
			stats.Alive++
		case o.replaced:
			stats.Replaced++
			n.routing.Remove(o.contact.ID)
		default:
			// Only evict on silence, not on our own cancellation:
			// a refresh interrupted by shutdown must not empty
			// the table it was about to save.
			if ctx.Err() == nil {
				stats.Removed++
				n.routing.Remove(o.contact.ID)
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return stats, err
	}

	// Explore a few stale buckets. With no contacts at all there
	// is nobody to ask, and lookups would only error.
	if n.routing.Len() == 0 {
		return stats, nil
	}
	buckets := n.routing.StaleBuckets(cutoff)
	for _, bucket := range pickBuckets(buckets, refreshBucketLookups) {
		if err := ctx.Err(); err != nil {
			return stats, err
		}
		target, err := RandomBucketID(n.id, bucket)
		if err != nil {
			continue
		}
		// Failure is uninteresting: the closest nodes may all be
		// gone, which the ping phase of the next refresh evicts.
		_, _ = n.lookupNodes(ctx, target)
		stats.Buckets++
	}
	return stats, nil
}

// pickBuckets chooses up to limit buckets spread across the stale
// list rather than clustered at one end, starting from a random
// offset so successive refreshes cover different corners.
func pickBuckets(stale []int, limit int) []int {
	if len(stale) <= limit {
		return stale
	}
	var raw [1]byte
	start := 0
	if _, err := rand.Read(raw[:]); err == nil {
		start = int(raw[0]) % len(stale)
	}
	out := make([]int, 0, limit)
	step := len(stale) / limit
	for i := 0; i < limit; i++ {
		out = append(out, stale[(start+i*step)%len(stale)])
	}
	return out
}
