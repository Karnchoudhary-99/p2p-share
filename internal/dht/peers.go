package dht

import (
	"sort"
	"sync"
	"time"
)

// Peer-store bounds. A DHT node is a public UDP endpoint, so every
// structure a remote peer can grow is capped: one swarm cannot
// flood a node with addresses, and one node cannot be made to
// remember unbounded swarms.
const (
	// DefaultPeerTTL is how long an announced peer stays listed
	// without re-announcing. Seeders re-announce well inside it.
	DefaultPeerTTL = 15 * time.Minute
	// MaxPeersPerRoot bounds addresses stored for one root hash.
	MaxPeersPerRoot = 100
	// MaxRoots bounds distinct root hashes one node stores peers for.
	MaxRoots = 10000
)

// PeerStore holds, per manifest root hash, the TCP addresses of
// peers that announced themselves for that swarm. Entries expire
// unless refreshed, so a crashed seeder disappears on its own.
// It is safe for concurrent use.
type PeerStore struct {
	mu    sync.Mutex
	ttl   time.Duration
	now   func() time.Time
	roots map[ID]map[string]time.Time // root -> addr -> expiry
}

// NewPeerStore returns a store whose entries live for ttl
// (DefaultPeerTTL when non-positive).
func NewPeerStore(ttl time.Duration) *PeerStore {
	if ttl <= 0 {
		ttl = DefaultPeerTTL
	}
	return &PeerStore{
		ttl:   ttl,
		now:   time.Now,
		roots: make(map[ID]map[string]time.Time),
	}
}

// Add records (or refreshes) addr as a peer for root. It reports
// whether the address is stored afterwards: false for a malformed
// address, a full swarm, or a store already tracking MaxRoots
// other swarms. Refreshing an existing address always succeeds.
func (s *PeerStore) Add(root ID, addr string) bool {
	if ValidateAddr(addr) != nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	s.pruneLocked(now)
	peers, ok := s.roots[root]
	if !ok {
		if len(s.roots) >= MaxRoots {
			return false
		}
		peers = make(map[string]time.Time)
		s.roots[root] = peers
	}
	if _, exists := peers[addr]; !exists && len(peers) >= MaxPeersPerRoot {
		return false
	}
	peers[addr] = now.Add(s.ttl)
	return true
}

// Get returns the unexpired peer addresses for root, sorted for
// stable output, at most MaxPeersPerRoot of them.
func (s *PeerStore) Get(root ID) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(s.now())
	peers := s.roots[root]
	out := make([]string, 0, len(peers))
	for addr := range peers {
		out = append(out, addr)
	}
	sort.Strings(out)
	return out
}

// Roots returns how many swarms currently have stored peers.
func (s *PeerStore) Roots() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pruneLocked(s.now())
	return len(s.roots)
}

// pruneLocked drops expired entries and now-empty roots. It runs
// on every access; the caps keep the scan bounded.
func (s *PeerStore) pruneLocked(now time.Time) {
	for root, peers := range s.roots {
		for addr, expiry := range peers {
			if !expiry.After(now) {
				delete(peers, addr)
			}
		}
		if len(peers) == 0 {
			delete(s.roots, root)
		}
	}
}
