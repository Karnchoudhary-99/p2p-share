package swarm

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/peer"
)

// Peer bans are the node's memory of provably corrupt senders.
//
// A peer that sends a piece whose bytes do not hash to the
// manifest has been caught, not suspected: an honest node
// re-verifies pieces before serving them, and TCP does not
// silently rewrite payloads, so a hash mismatch means the sender
// does not hold what it claims. Dropping that one connection is
// not enough — the same address can reconnect (or be re-dialled
// from a tracker, DHT or peer-exchange hint) and waste the same
// bandwidth again. So the address is banned for a while:
// refused before the handshake in both directions, exactly like
// a blocklisted address, until the ban expires.
//
// Only proof bans. Timeouts, disconnects, chokes and protocol
// errors never do: a slow or buggy peer is dropped, not
// punished. A block assembly that fails its hash bans only when
// one peer contributed every block, because only then is the
// corrupt sender provable (see blocks.go).
//
// The ban keys on the IP address, not the peer ID (random per
// restart, trivially changed) and not the port (likewise). That
// has a cost: honest peers behind the same NAT address as a
// corrupt one are refused too, for the ban's duration. The
// duration is therefore bounded and configurable, and bans can
// be switched off entirely (-ban-corrupt 0); the operator's
// blocklist remains the tool for addresses that should never be
// talked to at all. Bans live in memory only — a restart starts
// with a clean slate, which is also the honest peer's way back
// in early.
//
// IPv6 privacy addresses rotate inside a prefix, so an exact-IP
// ban is weaker there; blocking the prefix is again the
// blocklist's job, not a guess this code makes on its own.

// DefaultBanDuration is how long a corrupt sender stays banned
// unless ConfigurePeerBans says otherwise.
const DefaultBanDuration = time.Hour

// maxBannedPeers bounds the ban registry. A ban requires a
// completed connection that sent provably corrupt bytes, so
// filling the registry is already expensive for an attacker;
// the cap only stops a long-lived node accumulating entries
// without bound. At the cap, expired bans go first, then the
// ban closest to expiring.
const maxBannedPeers = 4096

// ErrPeerBanned is returned when a connection is refused because
// the peer's address is currently banned for sending corrupt
// data. For inbound connections the socket is already closed
// when this is returned.
var ErrPeerBanned = errors.New("peer address is banned for sending corrupt data")

// peerBans is the node's ban registry plus refusal counters. It
// has its own mutex: checks happen on accept and dial paths,
// outside the node's peer lock.
type peerBans struct {
	mu       sync.Mutex
	duration time.Duration
	until    map[netip.Addr]time.Time
	banned   int64 // bans imposed over the node's lifetime
	inbound  int64 // inbound connections refused
	outbound int64 // outbound dials refused (pre- or post-dial)
}

// configure sets the ban duration for future bans. A duration of
// zero or less disables banning and clears every active ban:
// switching the feature off is the operator saying nobody is
// banned. Existing bans otherwise keep the expiry they were
// given.
func (b *peerBans) configure(duration time.Duration) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.duration = duration
	if duration <= 0 {
		b.until = nil
	}
}

// recordCorrupt bans addr's IP until now+duration and reports
// whether a ban is in force for it afterwards. It is a no-op
// (false) when banning is disabled or the address carries no IP
// to key on (net.Pipe in tests): there is nothing stable to
// refuse next time. Re-banning an already banned address
// extends its expiry without counting as a second ban.
func (b *peerBans) recordCorrupt(addr net.Addr, now time.Time) bool {
	ip, ok := ipFromAddr(addr)
	if !ok {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.duration <= 0 {
		return false
	}
	if b.until == nil {
		b.until = make(map[netip.Addr]time.Time)
	}
	b.pruneLocked(now)
	if _, active := b.until[ip]; !active {
		if len(b.until) >= maxBannedPeers {
			b.evictLocked()
		}
		b.banned++
	}
	b.until[ip] = now.Add(b.duration)
	return true
}

// bannedIP reports whether ip is currently banned, expiring the
// entry if its time has passed.
func (b *peerBans) bannedIP(ip netip.Addr, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	until, ok := b.until[ip]
	if !ok {
		return false
	}
	if !now.Before(until) {
		delete(b.until, ip)
		return false
	}
	return true
}

// isBannedHostPort reports whether a "host:port" address names
// a banned IP literal, without counting a refusal. Peer
// exchange uses it to keep banned addresses out of the gossip
// registry; hostnames are not judgeable here.
func (b *peerBans) isBannedHostPort(hostPort string, now time.Time) bool {
	ip, ok := ipFromHostPort(hostPort)
	return ok && b.bannedIP(ip, now)
}

// refuseInbound reports whether an inbound connection from addr
// is banned, counting the refusal.
func (b *peerBans) refuseInbound(addr net.Addr, now time.Time) bool {
	ip, ok := ipFromAddr(addr)
	if !ok || !b.bannedIP(ip, now) {
		return false
	}
	b.mu.Lock()
	b.inbound++
	b.mu.Unlock()
	return true
}

// refuseOutboundHostPort is the pre-dial check: it only fires
// for IP literals, since a hostname is not judgeable until it
// resolves.
func (b *peerBans) refuseOutboundHostPort(hostPort string, now time.Time) bool {
	ip, ok := ipFromHostPort(hostPort)
	if !ok || !b.bannedIP(ip, now) {
		return false
	}
	b.mu.Lock()
	b.outbound++
	b.mu.Unlock()
	return true
}

// refuseOutboundAddr is the post-dial check against the address
// the dial actually reached.
func (b *peerBans) refuseOutboundAddr(addr net.Addr, now time.Time) bool {
	ip, ok := ipFromAddr(addr)
	if !ok || !b.bannedIP(ip, now) {
		return false
	}
	b.mu.Lock()
	b.outbound++
	b.mu.Unlock()
	return true
}

// snapshot reports active bans and lifetime counters, expiring
// stale entries first so the active count is honest.
func (b *peerBans) snapshot(now time.Time) (active, banned, inbound, outbound int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pruneLocked(now)
	return int64(len(b.until)), b.banned, b.inbound, b.outbound
}

// pruneLocked drops expired bans. Caller holds b.mu.
func (b *peerBans) pruneLocked(now time.Time) {
	for ip, until := range b.until {
		if !now.Before(until) {
			delete(b.until, ip)
		}
	}
}

// evictLocked drops the ban closest to expiring. Caller holds
// b.mu and has pruned, so every entry is still active.
func (b *peerBans) evictLocked() {
	var victim netip.Addr
	var soonest time.Time
	for ip, until := range b.until {
		if soonest.IsZero() || until.Before(soonest) {
			victim, soonest = ip, until
		}
	}
	delete(b.until, victim)
}

// ipFromAddr extracts the IP from a connection address,
// normalised so an IPv4 peer reached over an IPv4-mapped IPv6
// socket keys identically to the same peer over plain IPv4, and
// a zone (fe80::1%eth0) does not split one peer into two bans.
func ipFromAddr(addr net.Addr) (netip.Addr, bool) {
	if addr == nil {
		return netip.Addr{}, false
	}
	if tcp, ok := addr.(*net.TCPAddr); ok && tcp.IP != nil {
		if ip, ok := netip.AddrFromSlice(tcp.IP); ok {
			return ip.Unmap().WithZone(""), true
		}
		return netip.Addr{}, false
	}
	return ipFromHostPort(addr.String())
}

// ipFromHostPort extracts the IP from a "host:port" peer address
// when the host is an IP literal. Hostnames return false: they
// can only be judged after dialling.
func ipFromHostPort(hostPort string) (netip.Addr, bool) {
	host, _, err := net.SplitHostPort(hostPort)
	if err != nil {
		return netip.Addr{}, false
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return ip.Unmap().WithZone(""), true
}

// ConfigurePeerBans sets how long a peer caught sending corrupt
// data stays banned. Zero or negative disables banning and
// clears active bans. Safe to call while serving or
// downloading; live connections are judged by the bans in force
// when they arrived, except that a ban imposed mid-flight
// closes the banned address's other connections (see
// banCorruptPeer).
func (n *Node) ConfigurePeerBans(duration time.Duration) {
	n.bans.configure(duration)
}

// banCorruptPeer bans the address a corrupt piece arrived from
// and closes that peer's other live connections — same IP and
// same peer ID, i.e. the same sender on another socket. Other
// peers behind the same NAT address keep their live
// connections: the proof names one sender, and cutting honest
// neighbours mid-transfer would punish them for an address
// they happen to share. (New connections from the address are
// refused until expiry; that collateral is the documented cost
// of an IP ban.) It reports whether a ban is in force. Callers
// still return their hash-mismatch error, which drops the
// caught connection through the normal path.
func (n *Node) banCorruptPeer(from *peer.Conn) bool {
	if !n.bans.recordCorrupt(from.RemoteAddr(), time.Now()) {
		return false
	}
	ip, ok := ipFromAddr(from.RemoteAddr())
	if !ok {
		return true
	}
	n.mu.Lock()
	// The banned address leaves the gossip registry too: we
	// will not dial it, and we will not introduce it to anyone
	// else. (Other nodes make their own judgement; a ban is
	// local evidence, not a verdict to broadcast.)
	for known := range n.knownPeers {
		if knownIP, ok := ipFromHostPort(known); ok && knownIP == ip {
			delete(n.knownPeers, known)
		}
	}
	var doomed []*peer.Conn
	for c := range n.peers {
		if c == from || c.RemoteID != from.RemoteID {
			continue
		}
		if peerIP, ok := ipFromAddr(c.RemoteAddr()); ok && peerIP == ip {
			doomed = append(doomed, c)
		}
	}
	n.mu.Unlock()
	for _, c := range doomed {
		c.Close()
	}
	return true
}

// rejectCorruptPiece is the shared verdict for a whole piece
// that failed verification: ban the sender and return the
// error that drops its connection. An out-of-range index is
// not banned — it proves a buggy or confused client, not
// corrupt data for this manifest — but a wrong-length or
// hash-mismatching piece for a real index is proof, and proof
// bans.
func (n *Node) rejectCorruptPiece(from *peer.Conn, index int) error {
	if index < 0 || index >= len(n.m.Pieces) {
		return fmt.Errorf("reject piece %d from %s: index out of range", index, from.RemoteAddr())
	}
	if n.banCorruptPeer(from) {
		return fmt.Errorf("reject piece %d from %s: hash mismatch (peer banned)", index, from.RemoteAddr())
	}
	return fmt.Errorf("reject piece %d from %s: hash mismatch", index, from.RemoteAddr())
}

// IsBanned reports whether addr (host:port) names an address
// currently banned for sending corrupt data. Only IP literals
// can be judged without dialling; a hostname returns false
// here and is judged after it resolves, on the dial path.
func (n *Node) IsBanned(addr string) bool {
	return n.bans.isBannedHostPort(addr, time.Now())
}
