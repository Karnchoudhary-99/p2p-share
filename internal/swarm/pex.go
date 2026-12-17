package swarm

import (
	"sort"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/peer"
)

// Peer exchange: connected peers gossip listen addresses of other
// swarm members (wire type 11, see internal/peer). A node remembers
// addresses it dialled successfully and addresses peers gossiped to
// it, tells each new connection what it knows, and re-gossips newly
// learned addresses to its other connections, so knowledge spreads
// through the swarm without any central point. A downloading node
// also dials newly learned addresses (see Download), which is how
// one starting peer turns into a full swarm.
//
// Gossiped addresses are untrusted hints, like tracker results:
// dialling a bad one wastes one connection attempt, and the
// handshake plus piece hashes decide everything after that. The
// bounds below keep a hostile or buggy peer from turning gossip
// into unbounded state or dialling: a capped registry with oldest
// eviction, a per-connection message cap, and a cap on how many
// peers one download will dial in total.

const (
	// maxKnownPeers bounds the remembered-address registry.
	maxKnownPeers = 256
	// maxPeerExchangePerConn bounds peer-exchange messages accepted
	// on one connection. Honest traffic is one snapshot on connect
	// plus one small message per newly learned batch; sixteen is
	// generous headroom, and past it the peer is flooding.
	maxPeerExchangePerConn = 16
)

// ConfigureAdvertiseAddr sets the listen address this node
// gossips as its own, so peers can pass it on and newcomers can
// dial us directly. Call it with the address peers should dial
// (the public/announce address, not a wildcard bind). An empty
// address clears it: the node then gossips only other peers'
// addresses and cannot be reached by gossip alone. Invalid
// addresses are rejected and the previous value kept.
func (n *Node) ConfigureAdvertiseAddr(addr string) error {
	if addr == "" {
		n.mu.Lock()
		n.advertiseAddr = ""
		n.mu.Unlock()
		return nil
	}
	normalised, err := peer.NormalizePeerAddr(addr)
	if err != nil {
		return err
	}
	n.mu.Lock()
	n.advertiseAddr = normalised
	// Our own address is never a "known peer" to dial.
	delete(n.knownPeers, normalised)
	n.mu.Unlock()
	return nil
}

// AdvertiseAddr is the listen address this node gossips as its
// own, or "" if none is configured.
func (n *Node) AdvertiseAddr() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.advertiseAddr
}

// ConfigurePeerExchange turns peer exchange on or off. It is on by
// default. Off means: send no gossip (our listen address and known
// peers stay private to the connections we chose), ignore gossip
// received, and never dial a gossiped address. Explicit peers,
// tracker and DHT discovery are unaffected.
func (n *Node) ConfigurePeerExchange(enabled bool) {
	n.mu.Lock()
	n.pexEnabled = enabled
	n.mu.Unlock()
}

func (n *Node) peerExchangeEnabled() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.pexEnabled
}

// KnownPeers lists the peer listen addresses this node currently
// remembers, freshest first. It excludes our own advertised
// address. The list is what peer exchange gossips from.
func (n *Node) KnownPeers() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.knownPeersLocked("")
}

// knownPeersLocked is KnownPeers with an extra address excluded
// (the recipient of a gossip message, who hardly needs its own
// address back). Caller holds n.mu.
func (n *Node) knownPeersLocked(exclude string) []string {
	type entry struct {
		addr string
		seen time.Time
	}
	entries := make([]entry, 0, len(n.knownPeers))
	for addr, seen := range n.knownPeers {
		if addr == exclude || addr == n.advertiseAddr {
			continue
		}
		if n.bans.isBannedHostPort(addr, time.Now()) {
			continue
		}
		entries = append(entries, entry{addr, seen})
	}
	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].seen.Equal(entries[j].seen) {
			return entries[i].seen.After(entries[j].seen)
		}
		return entries[i].addr < entries[j].addr
	})
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.addr
	}
	return out
}

// peerExchangeSnapshot is what to tell a newly connected peer:
// our own advertised address first (so it can dial us later and
// pass us on), then the freshest known peers, capped at the wire
// limit. exclude is the recipient's own dial address when known.
func (n *Node) peerExchangeSnapshot(exclude string) []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.pexEnabled {
		return nil
	}
	var out []string
	if n.advertiseAddr != "" && n.advertiseAddr != exclude {
		out = append(out, n.advertiseAddr)
	}
	out = append(out, n.knownPeersLocked(exclude)...)
	if len(out) > peer.MaxPeerExchangeAddrs {
		out = out[:peer.MaxPeerExchangeAddrs]
	}
	return out
}

// sendPeerExchange gossips the snapshot to one connection.
// Failures are ignored: a dead connection's receive loop reports
// the real error, and gossip must never kill a healthy transfer.
func (n *Node) sendPeerExchange(c *peer.Conn, exclude string) {
	addrs := n.peerExchangeSnapshot(exclude)
	if len(addrs) == 0 {
		return
	}
	if err := c.SendPeerExchange(addrs); err == nil {
		n.mu.Lock()
		n.pexSent++
		n.mu.Unlock()
	}
}

// learnPeers folds addresses into the registry and returns the
// ones that were genuinely new. New addresses are re-gossiped to
// every other live connection (not source, which just told us), so
// knowledge propagates hop by hop; because only new addresses are
// re-gossiped, propagation stops as soon as everyone knows.
// Invalid addresses and our own advertised address are skipped.
// With peer exchange off, nothing is learned or gossiped.
func (n *Node) learnPeers(addrs []string, source *peer.Conn) []string {
	now := time.Now()
	n.mu.Lock()
	if !n.pexEnabled {
		n.mu.Unlock()
		return nil
	}
	var fresh []string
	for _, addr := range addrs {
		normalised, err := peer.NormalizePeerAddr(addr)
		if err != nil || normalised == n.advertiseAddr {
			continue
		}
		// A banned address is not learned, gossiped or dialled:
		// re-gossip must not launder a corrupt sender back in.
		if n.bans.isBannedHostPort(normalised, now) {
			continue
		}
		if _, known := n.knownPeers[normalised]; !known {
			fresh = append(fresh, normalised)
		}
		n.knownPeers[normalised] = now
	}
	// Bound the registry: evict least-recently-seen first. A
	// just-learned address has the newest timestamp, so eviction
	// never drops the batch being learned unless the batch itself
	// exceeds the cap (it cannot: one message carries at most 50).
	for len(n.knownPeers) > maxKnownPeers {
		oldest, oldestSeen := "", time.Time{}
		for addr, seen := range n.knownPeers {
			if oldest == "" || seen.Before(oldestSeen) {
				oldest, oldestSeen = addr, seen
			}
		}
		delete(n.knownPeers, oldest)
	}
	n.pexLearned += int64(len(fresh))
	var targets []*peer.Conn
	if len(fresh) > 0 {
		for c := range n.peers {
			if c != source {
				targets = append(targets, c)
			}
		}
	}
	n.mu.Unlock()

	if len(fresh) > 0 && len(targets) > 0 {
		// One message per target, capped at the wire limit. fresh
		// comes from one message (<=50) or one dial, so it fits.
		for _, c := range targets {
			if err := c.SendPeerExchange(fresh); err == nil {
				n.mu.Lock()
				n.pexSent++
				n.mu.Unlock()
			}
		}
	}
	return fresh
}

// handlePeerExchange validates one incoming gossip message and
// learns from it, returning newly learned addresses (a download
// dials them). A malformed payload is a protocol violation and
// returns an error; with peer exchange off the payload is still
// validated — a peer speaking garbage is dropped either way — but
// nothing is learned.
func (n *Node) handlePeerExchange(msg *peer.Message, source *peer.Conn) ([]string, error) {
	addrs, err := msg.PeerExchange()
	if err != nil {
		return nil, err
	}
	n.mu.Lock()
	n.pexReceived++
	enabled := n.pexEnabled
	n.mu.Unlock()
	if !enabled {
		return nil, nil
	}
	return n.learnPeers(addrs, source), nil
}

func (n *Node) recordPeerExchangeDialed() {
	n.mu.Lock()
	n.pexDialed++
	n.mu.Unlock()
}
