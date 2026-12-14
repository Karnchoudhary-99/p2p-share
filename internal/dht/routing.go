package dht

import (
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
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

// RoutingTable is a node's view of the DHT: 256 k-buckets, one per
// possible first-differing-bit position relative to the node's own
// ID. It is safe for concurrent use.
type RoutingTable struct {
	mu      sync.Mutex
	self    ID
	buckets [IDSize * 8][]Contact
	size    int
}

// NewRoutingTable returns an empty table for the node with ID self.
func NewRoutingTable(self ID) *RoutingTable {
	return &RoutingTable{self: self}
}

// Self returns the owning node's ID.
func (t *RoutingTable) Self() ID { return t.self }

// Add records a contact, most-recently-seen last in its bucket.
// Re-adding a known ID refreshes its address and recency. When the
// bucket is full a new contact is dropped rather than evicting a
// long-lived one: nodes that have stayed reachable are statistically
// likely to stay reachable (the Kademlia insight), and a dropped
// newcomer can still be reached through other buckets' paths.
// Add reports whether the contact is in the table afterwards.
// The node's own ID and malformed contacts are never added.
func (t *RoutingTable) Add(c Contact) bool {
	if c.ID.IsZero() || c.ID == t.self || ValidateAddr(c.Addr) != nil {
		return false
	}
	idx := BucketIndex(t.self, c.ID)
	t.mu.Lock()
	defer t.mu.Unlock()
	bucket := t.buckets[idx]
	for i, existing := range bucket {
		if existing.ID == c.ID {
			bucket = append(bucket[:i], bucket[i+1:]...)
			t.buckets[idx] = append(bucket, c)
			return true
		}
	}
	if len(bucket) >= BucketSize {
		return false
	}
	t.buckets[idx] = append(bucket, c)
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
		if existing.ID == id {
			t.buckets[idx] = append(bucket[:i], bucket[i+1:]...)
			t.size--
			return
		}
	}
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
		all = append(all, bucket...)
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
