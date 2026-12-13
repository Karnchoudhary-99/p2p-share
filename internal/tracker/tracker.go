// Package tracker implements a small HTTP tracker for peer discovery.
//
// A tracker does not move file data. Peers announce the manifest root
// hash they serve and the TCP address other peers can dial; a leecher
// announces (optionally without an address, when it is not listening)
// and receives the addresses currently registered for that root hash.
// Entries expire unless refreshed, so a crashed peer disappears from
// the swarm on its own. Piece hashes in the manifest remain the trust
// anchor: a tracker can return wrong or hostile addresses, but it
// cannot make a leecher accept a bad piece.
package tracker

import (
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Defaults for a tracker serving a small swarm.
const (
	// DefaultTTL is how long an announce stays valid without refresh.
	DefaultTTL = 90 * time.Second
	// DefaultInterval is the re-announce interval told to clients.
	// It is comfortably below DefaultTTL so one lost announce does
	// not drop a live peer from the swarm.
	DefaultInterval = 30 * time.Second
	// MaxPeersPerSwarm bounds one swarm's registry size.
	MaxPeersPerSwarm = 200
	// MaxPeersReturned bounds one announce response.
	MaxPeersReturned = 50
	// MaxSwarms bounds how many distinct root hashes one tracker holds.
	MaxSwarms = 10000
)

// Event is the lifecycle marker on an announce.
type Event string

const (
	EventStarted Event = "started"
	EventStopped Event = "stopped"
	// EventNone is a plain refresh / query announce.
	EventNone Event = ""
)

// Announce is one peer's registration (or query) for one swarm.
type Announce struct {
	// RootHash is the manifest root hash, hex-encoded SHA-256.
	RootHash string `json:"root_hash"`
	// Addr is the host:port other peers should dial. Empty means
	// query-only: the announcer is not listening (a plain leecher)
	// and is not registered.
	Addr string `json:"addr,omitempty"`
	// Event is started, stopped, or empty for a refresh.
	Event Event `json:"event,omitempty"`
	// Complete reports that the announcer holds every piece.
	Complete bool `json:"complete,omitempty"`
}

// Response is what a tracker returns for an announce.
type Response struct {
	// Peers are dialable addresses of other peers in the swarm,
	// sorted for stable output. The announcer's own address is
	// never included.
	Peers []string `json:"peers"`
	// IntervalSeconds is how often the client should re-announce.
	IntervalSeconds int `json:"interval_seconds"`
	// Complete is the number of registered seeders in the swarm.
	Complete int `json:"complete"`
	// Incomplete is the number of registered non-seeders.
	Incomplete int `json:"incomplete"`
}

type entry struct {
	addr     string
	complete bool
	expires  time.Time
}

// Registry is the in-memory swarm table behind a tracker. It is safe
// for concurrent use.
type Registry struct {
	mu       sync.Mutex
	ttl      time.Duration
	interval time.Duration
	now      func() time.Time
	swarms   map[string]map[string]*entry // root hash -> addr -> entry
}

// NewRegistry returns a registry with the given entry TTL and
// re-announce interval. Non-positive values take the defaults.
func NewRegistry(ttl, interval time.Duration) *Registry {
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	if interval <= 0 {
		interval = DefaultInterval
	}
	return &Registry{
		ttl:      ttl,
		interval: interval,
		now:      time.Now,
		swarms:   make(map[string]map[string]*entry),
	}
}

// ValidateRootHash checks that s is a hex-encoded SHA-256 and returns
// its normalised lower-case form.
func ValidateRootHash(s string) (string, error) {
	raw, err := hex.DecodeString(s)
	if err != nil || len(raw) != 32 {
		return "", fmt.Errorf("root_hash %q is not a hex SHA-256", s)
	}
	return strings.ToLower(s), nil
}

// ValidateAddr checks that s is a dialable host:port with a real port.
// The host may be an IP or a DNS name; it is not resolved here.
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

var errSwarmFull = errors.New("swarm is full")
var errTooManySwarms = errors.New("tracker is tracking too many swarms")

// Announce validates and applies one announce, returning the swarm's
// other peers. A stopped event removes the announcer; an empty Addr
// is a query that registers nothing.
func (r *Registry) Announce(a Announce) (Response, error) {
	root, err := ValidateRootHash(a.RootHash)
	if err != nil {
		return Response{}, err
	}
	switch a.Event {
	case EventNone, EventStarted, EventStopped:
	default:
		return Response{}, fmt.Errorf("unknown event %q", a.Event)
	}
	if a.Addr != "" {
		if err := ValidateAddr(a.Addr); err != nil {
			return Response{}, err
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	r.pruneLocked(now)

	swarm, ok := r.swarms[root]
	if !ok {
		if a.Event == EventStopped || a.Addr == "" {
			// Nothing to remove and nothing to register: an
			// empty swarm answer, and no state created for a
			// root hash nobody serves.
			return r.responseLocked(nil, a.Addr), nil
		}
		if len(r.swarms) >= MaxSwarms {
			return Response{}, errTooManySwarms
		}
		swarm = make(map[string]*entry)
		r.swarms[root] = swarm
	}

	switch {
	case a.Event == EventStopped:
		delete(swarm, a.Addr)
	case a.Addr != "":
		if _, exists := swarm[a.Addr]; !exists && len(swarm) >= MaxPeersPerSwarm {
			return Response{}, errSwarmFull
		}
		swarm[a.Addr] = &entry{addr: a.Addr, complete: a.Complete, expires: now.Add(r.ttl)}
	}
	if len(swarm) == 0 {
		delete(r.swarms, root)
		return r.responseLocked(nil, a.Addr), nil
	}
	return r.responseLocked(swarm, a.Addr), nil
}

// responseLocked builds a Response from a swarm, excluding self.
func (r *Registry) responseLocked(swarm map[string]*entry, self string) Response {
	resp := Response{
		Peers:           []string{},
		IntervalSeconds: int(r.interval / time.Second),
	}
	for addr, e := range swarm {
		if e.complete {
			resp.Complete++
		} else {
			resp.Incomplete++
		}
		if addr != self {
			resp.Peers = append(resp.Peers, addr)
		}
	}
	sort.Strings(resp.Peers)
	if len(resp.Peers) > MaxPeersReturned {
		resp.Peers = resp.Peers[:MaxPeersReturned]
	}
	return resp
}

// pruneLocked drops expired entries and empty swarms.
func (r *Registry) pruneLocked(now time.Time) {
	for root, swarm := range r.swarms {
		for addr, e := range swarm {
			if !now.Before(e.expires) {
				delete(swarm, addr)
			}
		}
		if len(swarm) == 0 {
			delete(r.swarms, root)
		}
	}
}

// Stats reports how many swarms and peers the registry currently holds.
func (r *Registry) Stats() (swarms, peers int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked(r.now())
	swarms = len(r.swarms)
	for _, swarm := range r.swarms {
		peers += len(swarm)
	}
	return swarms, peers
}
