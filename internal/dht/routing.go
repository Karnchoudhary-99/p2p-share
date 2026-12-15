package dht

import (
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// BucketSize (k in Kademlia) is how many contacts each bucket
// holds. Classic Kademlia uses 20; a p2p-share swarm is small and
// short-lived, so 8 keeps lookups cheap while still giving several
// independent paths to any key.
const BucketSize = 8

// Contact is one known DHT node: its ID and the UDP address its
// RPCs are answered on.
type Contact struct {
	ID   ID
	Addr string
}

// ValidateAddr checks that s is a dialable host:port with a real
// port. The host may be an IP or a DNS name; it is not resolved.
func ValidateAddr(s string) error {
	host, port, err := net.SplitHostPort(s)
	if err != nil {
		return fmt.Errorf("addr %q is not host:port: %w", s, err)
	}
	if host == "" {
		return fmt.Errorf("addr %q has no host", s)
	}
	if strings.ContainsAny(host, " \t\r\n/") {
		return fmt.Errorf("addr %q has an invalid host", s)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("addr %q has an invalid port", s)
	}
	return nil
}

// routingEntry is one contact plus when it was last heard from.
// The timestamp drives refresh: a contact nobody has heard from
// lately is pinged, and one that stays silent is evicted instead
// of being handed to every future lookup. A zero seen time means
// "loaded from disk, never verified by this process" — the most
// stale a contact can be.
type routingEntry struct {
	contact Contact
	seen    time.Time
}

// RoutingTable is a node's view of the DHT: 256 k-buckets, one per
// possible first-differing-bit position relative to the node's own
// ID. It is safe for concurrent use.
type RoutingTable struct {
	mu      sync.Mutex
	self    ID
	buckets [IDSize * 8][]routingEntry
	size    int
	now     func() time.Time
}

// NewRoutingTable returns an empty table for the node with ID self.
func NewRoutingTable(self ID) *RoutingTable {
	return &RoutingTable{self: self, now: time.Now}
}

// Self returns the owning node's ID.
func (t *RoutingTable) Self() ID { return t.self }

// Add records a contact, most-recently-seen last in its bucket,
// stamped as heard from now. Re-adding a known ID refreshes its
// address and recency. When the bucket is full a new contact is
// dropped rather than evicting a long-lived one: nodes that have
// stayed reachable are statistically likely to stay reachable
// (the Kademlia insight), and a dropped newcomer can still be
// reached through other buckets' paths. Add reports whether the
// contact is in the table afterwards. The node's own ID and
// malformed contacts are never added.
func (t *RoutingTable) Add(c Contact) bool {
	return t.addSeen(c, t.now())
}

// addSeen is Add with an explicit last-seen time. Persistence
// loads contacts through it with a zero time: an address read
// from a file is a hint, not evidence the node is still there,
// so it must look stale until this process hears from it.
func (t *RoutingTable) addSeen(c Contact, seen time.Time) bool {
	if c.ID.IsZero() || c.ID == t.self || ValidateAddr(c.Addr) != nil {
		return false
	}
	idx := BucketIndex(t.self, c.ID)
	t.mu.Lock()
	defer t.mu.Unlock()
	bucket := t.buckets[idx]
	for i, existing := range bucket {
		if existing.contact.ID == c.ID {
			bucket = append(bucket[:i], bucket[i+1:]...)
			t.buckets[idx] = append(bucket, routingEntry{contact: c, seen: seen})
			return true
		}
	}
	if len(bucket) >= BucketSize {
		return false
	}
	t.buckets[idx] = append(bucket, routingEntry{contact: c, seen: seen})
	t.size++
	return true
}

// Remove drops a contact, e.g. after it fails to answer an RPC.
// Removing an unknown ID is a no-op.
func (t *RoutingTable) Remove(id ID) {
	idx := BucketIndex(t.self, id)
	if idx < 0 {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	bucket := t.buckets[idx]
	for i, existing := range bucket {
		if existing.contact.ID == id {
			t.buckets[idx] = append(bucket[:i], bucket[i+1:]...)
			t.size--
			return
		}
	}
}

// RemoveAddr drops every contact at addr and returns how many
// went. An address is one node's socket: when it stops answering
// or answers under a new ID, any older contact claiming it is a
// ghost — and a ghost left in the table would be saved to the
// known-nodes file and retried on every future restart.
func (t *RoutingTable) RemoveAddr(addr string) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	removed := 0
	for idx, bucket := range t.buckets {
		kept := bucket[:0]
		for _, e := range bucket {
			if e.contact.Addr == addr {
				removed++
				t.size--
				continue
			}
			kept = append(kept, e)
		}
		// Zero the tail so dropped entries are not retained.
		for i := len(kept); i < len(bucket); i++ {
			bucket[i] = routingEntry{}
		}
		t.buckets[idx] = kept
	}
	return removed
}

// Len returns how many contacts the table holds.
func (t *RoutingTable) Len() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.size
}

// Closest returns up to n contacts nearest to target by XOR
// distance, nearest first. This is the answer to find_node and the
// starting shortlist for iterative lookups.
func (t *RoutingTable) Closest(target ID, n int) []Contact {
	if n <= 0 {
		return nil
	}
	t.mu.Lock()
	all := make([]Contact, 0, t.size)
	for _, bucket := range t.buckets {
		for _, e := range bucket {
			all = append(all, e.contact)
		}
	}
	t.mu.Unlock()
	sort.Slice(all, func(i, j int) bool {
		return Closer(target, all[i].ID, all[j].ID)
	})
	if len(all) > n {
		all = all[:n]
	}
	return all
}

// Contacts returns a snapshot of every contact in the table,
// sorted by ID so the result is deterministic — this is what
// persistence writes to disk, and a stable order keeps saved
// files diffable.
func (t *RoutingTable) Contacts() []Contact {
	t.mu.Lock()
	out := make([]Contact, 0, t.size)
	for _, bucket := range t.buckets {
		for _, e := range bucket {
			out = append(out, e.contact)
		}
	}
	t.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		return out[i].ID.String() < out[j].ID.String()
	})
	return out
}

// Stale returns the contacts not heard from since cutoff, oldest
// first (never-verified contacts, with a zero seen time, lead).
// Refresh pings exactly this list: fresh contacts are left alone,
// so a busy node's refresh costs almost no traffic.
func (t *RoutingTable) Stale(cutoff time.Time) []Contact {
	t.mu.Lock()
	var stale []routingEntry
	for _, bucket := range t.buckets {
		for _, e := range bucket {
			if e.seen.Before(cutoff) {
				stale = append(stale, e)
			}
		}
	}
	t.mu.Unlock()
	sort.Slice(stale, func(i, j int) bool {
		if !stale[i].seen.Equal(stale[j].seen) {
			return stale[i].seen.Before(stale[j].seen)
		}
		return stale[i].contact.ID.String() < stale[j].contact.ID.String()
	})
	out := make([]Contact, len(stale))
	for i, e := range stale {
		out[i] = e.contact
	}
	return out
}

// StaleBuckets returns the indices of buckets holding no contact
// heard from since cutoff — empty buckets included. Refresh runs
// a lookup toward a random ID in a few of these buckets, which is
// how Kademlia keeps the far corners of the table populated
// instead of only ever learning about nodes near itself.
func (t *RoutingTable) StaleBuckets(cutoff time.Time) []int {
	t.mu.Lock()
	defer t.mu.Unlock()
	var out []int
	for idx, bucket := range t.buckets {
		fresh := false
		for _, e := range bucket {
			if !e.seen.Before(cutoff) {
				fresh = true
				break
			}
		}
		if !fresh {
			out = append(out, idx)
		}
	}
	return out
}
