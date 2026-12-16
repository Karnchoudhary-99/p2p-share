package swarm

import (
	"errors"
	"net"
	"net/netip"
	"sync"
)

// Inbound connection limits bound how many peers may be connected
// to this node at once. Without them Serve accepts without limit:
// every accepted socket costs a goroutine and, until the handshake
// timeout fires, a slot a hostile or broken client can hold just by
// connecting and saying nothing. A few hundred silent sockets are
// enough to crowd out every honest leecher, so the cap is enforced
// at accept time — before the handshake — and a connection over the
// cap is closed immediately rather than queued.
const (
	// DefaultMaxInbound is the total inbound cap when none is
	// configured: generous for a popular seeder, small enough that
	// a connection flood stays a nuisance instead of an outage.
	DefaultMaxInbound = 100
	// DefaultMaxInboundPerIP caps simultaneous inbound connections
	// from one address, so a single source cannot take every slot.
	// It is deliberately not tiny: households, campuses and carrier
	// NATs put many honest peers behind one address.
	DefaultMaxInboundPerIP = 20
)

// ErrTooManyInboundConnections is returned by HandleConn when an
// inbound connection is refused by the connection limits. The
// connection is already closed when this is returned.
var ErrTooManyInboundConnections = errors.New("too many inbound connections")

// ConnectionLimits configures the inbound caps. A zero field means
// "use the default"; a negative field disables that cap entirely
// (the operator explicitly accepting the flood risk). Outbound
// connections (Connect, Download dials) are never counted: we chose
// those peers ourselves, and Download already caps how many it
// dials.
type ConnectionLimits struct {
	MaxInbound      int
	MaxInboundPerIP int
}

// effective resolves zero fields to the defaults and negative
// fields to 0, the internal spelling of "no cap".
func (l ConnectionLimits) effective() ConnectionLimits {
	resolve := func(v, def int) int {
		switch {
		case v == 0:
			return def
		case v < 0:
			return 0
		default:
			return v
		}
	}
	return ConnectionLimits{
		MaxInbound:      resolve(l.MaxInbound, DefaultMaxInbound),
		MaxInboundPerIP: resolve(l.MaxInboundPerIP, DefaultMaxInboundPerIP),
	}
}

// connLimiter tracks live inbound reservations against the caps.
// A reservation is taken before the handshake and held for the
// connection's whole life, so half-open and silent connections
// count exactly like established ones — that is the point.
type connLimiter struct {
	mu      sync.Mutex
	limits  ConnectionLimits // effective form
	total   int
	perIP   map[string]int
	refused int64
}

func newConnLimiter(limits ConnectionLimits) *connLimiter {
	return &connLimiter{limits: limits.effective(), perIP: make(map[string]int)}
}

// configure replaces the caps. It never drops a live connection:
// lowering a cap below the current count simply refuses new
// arrivals until departures bring the count back under it.
func (l *connLimiter) configure(limits ConnectionLimits) {
	l.mu.Lock()
	l.limits = limits.effective()
	l.mu.Unlock()
}

// reserve claims a slot for a connection from addr. On success it
// returns the release function, which must be called exactly when
// the connection ends (it is idempotent, so deferring it beside
// other cleanup is safe). On refusal it returns ok=false and counts
// the refusal; the caller closes the connection unhandshaken.
func (l *connLimiter) reserve(addr net.Addr) (release func(), ok bool) {
	key := ipKey(addr)
	l.mu.Lock()
	if (l.limits.MaxInbound > 0 && l.total >= l.limits.MaxInbound) ||
		(l.limits.MaxInboundPerIP > 0 && l.perIP[key] >= l.limits.MaxInboundPerIP) {
		l.refused++
		l.mu.Unlock()
		return nil, false
	}
	l.total++
	l.perIP[key]++
	l.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			l.total--
			if l.perIP[key]--; l.perIP[key] <= 0 {
				delete(l.perIP, key)
			}
			l.mu.Unlock()
		})
	}, true
}

// snapshot reports the live count, the effective caps (0 = no cap)
// and how many connections have been refused so far.
func (l *connLimiter) snapshot() (live int, limits ConnectionLimits, refused int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.total, l.limits, l.refused
}

// ipKey is the per-IP accounting key for a remote address: the IP
// alone, normalised so the same host arriving as IPv4 and as
// IPv4-in-IPv6 shares one budget. Non-TCP addresses (net.Pipe in
// tests) fall back to their string form, which keeps each such
// address in its own bucket rather than lumping them together.
func ipKey(addr net.Addr) string {
	if addr == nil {
		return ""
	}
	if tcp, ok := addr.(*net.TCPAddr); ok && tcp.IP != nil {
		if ip, ok := netip.AddrFromSlice(tcp.IP); ok {
			return ip.Unmap().String()
		}
	}
	if host, _, err := net.SplitHostPort(addr.String()); err == nil {
		if ip, err := netip.ParseAddr(host); err == nil {
			return ip.Unmap().String()
		}
	}
	return addr.String()
}
