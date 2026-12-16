package swarm

import (
	"errors"
	"net"
	"sync"

	"github.com/Karnchoudhary-99/p2p-share/internal/blocklist"
)

// The IP blocklist is the operator's "never talk to these
// addresses" list (see internal/blocklist for the file format).
// It is enforced in both directions and always before the
// handshake, so a blocked peer learns nothing about this node —
// not even that it serves this swarm:
//
//   - inbound: HandleConn checks the remote address before
//     reserving an inbound slot, so blocked arrivals also cannot
//     crowd honest peers out of the connection caps;
//   - outbound: Connect and Download refuse a blocked IP literal
//     before dialling, and re-check the connection's remote
//     address after dialling, which is what catches a hostname
//     that resolves into a blocked network;
//   - metadata: FetchManifestWithBlocklist skips blocked peers
//     the same way, so a magnet bootstrap never asks one.
//
// Blocked is not the same as untrusted-but-tolerated: tracker, DHT
// and peer-exchange hints may still name a blocked address (the
// node cannot stop others gossiping it), but no connection to it
// is ever completed. Refusals are counted in Stats so a run can
// report how much the list actually turned away.

// ErrPeerBlocked is returned when a connection is refused because
// the peer's address is on the node's blocklist. For inbound
// connections the socket is already closed when this is returned.
var ErrPeerBlocked = errors.New("peer address is blocklisted")

// blockGuard holds the node's current list plus refusal counters.
// It has its own mutex: checks happen on accept and dial paths,
// outside the node's peer lock.
type blockGuard struct {
	mu       sync.Mutex
	list     *blocklist.List
	inbound  int64 // inbound connections refused
	outbound int64 // outbound dials refused (pre- or post-dial)
}

func (g *blockGuard) configure(list *blocklist.List) {
	g.mu.Lock()
	g.list = list
	g.mu.Unlock()
}

func (g *blockGuard) current() *blocklist.List {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.list
}

// refuseInbound reports whether an inbound connection from addr is
// blocked, counting the refusal.
func (g *blockGuard) refuseInbound(addr net.Addr) bool {
	if !g.current().ContainsAddr(addr) {
		return false
	}
	g.mu.Lock()
	g.inbound++
	g.mu.Unlock()
	return true
}

// refuseOutboundHostPort is the pre-dial check: it only fires for
// IP literals, since a hostname is not judgeable until it resolves.
func (g *blockGuard) refuseOutboundHostPort(hostPort string) bool {
	if !g.current().ContainsHostPort(hostPort) {
		return false
	}
	g.mu.Lock()
	g.outbound++
	g.mu.Unlock()
	return true
}

// refuseOutboundAddr is the post-dial check against the address the
// dial actually reached.
func (g *blockGuard) refuseOutboundAddr(addr net.Addr) bool {
	if !g.current().ContainsAddr(addr) {
		return false
	}
	g.mu.Lock()
	g.outbound++
	g.mu.Unlock()
	return true
}

// snapshot reports the configured entry counts and refusal totals.
func (g *blockGuard) snapshot() (entries, inbound, outbound int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return int64(g.list.Len()), g.inbound, g.outbound
}

// ConfigureBlocklist replaces the node's IP blocklist; nil clears
// it. Safe to call while serving or downloading: live connections
// are never dropped, only new arrivals and dials are judged
// against the new list.
func (n *Node) ConfigureBlocklist(list *blocklist.List) {
	n.blocked.configure(list)
}

// Blocklist is the node's current list, or nil when none is set.
func (n *Node) Blocklist() *blocklist.List {
	return n.blocked.current()
}
