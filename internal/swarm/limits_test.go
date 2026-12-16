package swarm

import (
	"net"
	"sync"
	"testing"
)

func tcpAddr(ip string, port int) *net.TCPAddr {
	return &net.TCPAddr{IP: net.ParseIP(ip), Port: port}
}

func TestLimiterTotalCapAndRelease(t *testing.T) {
	l := newConnLimiter(ConnectionLimits{MaxInbound: 2, MaxInboundPerIP: -1})
	r1, ok1 := l.reserve(tcpAddr("192.0.2.1", 1001))
	_, ok2 := l.reserve(tcpAddr("192.0.2.2", 1002))
	_, ok3 := l.reserve(tcpAddr("192.0.2.3", 1003))
	if !ok1 || !ok2 || ok3 {
		t.Fatalf("reserve ok = %v,%v,%v, want true,true,false", ok1, ok2, ok3)
	}
	if live, _, refused := l.snapshot(); live != 2 || refused != 1 {
		t.Fatalf("snapshot live=%d refused=%d, want 2 and 1", live, refused)
	}
	// Releasing frees the slot for the next arrival, and releasing
	// twice does not free somebody else's slot.
	r1()
	r1()
	if _, ok := l.reserve(tcpAddr("192.0.2.3", 1003)); !ok {
		t.Fatal("reserve after release refused, want a freed slot")
	}
	if _, ok := l.reserve(tcpAddr("192.0.2.4", 1004)); ok {
		t.Fatal("reserve beyond cap accepted after double release")
	}
}

func TestLimiterPerIPCap(t *testing.T) {
	l := newConnLimiter(ConnectionLimits{MaxInbound: -1, MaxInboundPerIP: 2})
	// Same host, different source ports: one budget.
	for port := 2001; port <= 2002; port++ {
		if _, ok := l.reserve(tcpAddr("198.51.100.7", port)); !ok {
			t.Fatalf("reserve port %d refused under per-IP cap", port)
		}
	}
	if _, ok := l.reserve(tcpAddr("198.51.100.7", 2003)); ok {
		t.Fatal("third connection from one IP accepted over per-IP cap")
	}
	// A different host is unaffected.
	if _, ok := l.reserve(tcpAddr("198.51.100.8", 2003)); !ok {
		t.Fatal("connection from another IP refused by per-IP cap")
	}
}

func TestLimiterIPv4InIPv6SharesBudget(t *testing.T) {
	l := newConnLimiter(ConnectionLimits{MaxInbound: -1, MaxInboundPerIP: 1})
	if _, ok := l.reserve(tcpAddr("203.0.113.9", 3001)); !ok {
		t.Fatal("first reserve refused")
	}
	// The same host arriving over a dual-stack socket presents as
	// IPv4-in-IPv6; it must not get a second budget.
	if _, ok := l.reserve(tcpAddr("::ffff:203.0.113.9", 3002)); ok {
		t.Fatal("IPv4-in-IPv6 form got its own per-IP budget")
	}
}

func TestLimiterDefaultsAndDisabled(t *testing.T) {
	l := newConnLimiter(ConnectionLimits{})
	_, limits, _ := l.snapshot()
	if limits.MaxInbound != DefaultMaxInbound || limits.MaxInboundPerIP != DefaultMaxInboundPerIP {
		t.Fatalf("default limits = %+v, want %d/%d", limits, DefaultMaxInbound, DefaultMaxInboundPerIP)
	}
	l.configure(ConnectionLimits{MaxInbound: -1, MaxInboundPerIP: -1})
	_, limits, _ = l.snapshot()
	if limits.MaxInbound != 0 || limits.MaxInboundPerIP != 0 {
		t.Fatalf("disabled limits = %+v, want both 0 (no cap)", limits)
	}
	for i := 0; i < DefaultMaxInbound+5; i++ {
		if _, ok := l.reserve(tcpAddr("192.0.2.1", 4000+i)); !ok {
			t.Fatalf("reserve %d refused with caps disabled", i)
		}
	}
}

func TestLimiterLoweringCapKeepsLiveConnections(t *testing.T) {
	l := newConnLimiter(ConnectionLimits{MaxInbound: 3, MaxInboundPerIP: -1})
	releases := make([]func(), 0, 3)
	for i := 0; i < 3; i++ {
		r, ok := l.reserve(tcpAddr("192.0.2.1", 5000+i))
		if !ok {
			t.Fatalf("reserve %d refused under cap 3", i)
		}
		releases = append(releases, r)
	}
	// Lowering the cap below the live count drops nobody, but new
	// arrivals wait until departures bring the count under it.
	l.configure(ConnectionLimits{MaxInbound: 1, MaxInboundPerIP: -1})
	if _, ok := l.reserve(tcpAddr("192.0.2.2", 5010)); ok {
		t.Fatal("reserve accepted while live count is over the lowered cap")
	}
	releases[0]()
	releases[1]()
	if _, ok := l.reserve(tcpAddr("192.0.2.2", 5010)); ok {
		t.Fatal("reserve accepted at the lowered cap, want refusal until below it")
	}
	releases[2]()
	if _, ok := l.reserve(tcpAddr("192.0.2.2", 5010)); !ok {
		t.Fatal("reserve refused after count fell below the lowered cap")
	}
}

func TestLimiterConcurrentReserveNeverExceedsCap(t *testing.T) {
	const cap = 10
	l := newConnLimiter(ConnectionLimits{MaxInbound: cap, MaxInboundPerIP: -1})
	var wg sync.WaitGroup
	accepted := make(chan bool, 64)
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(port int) {
			defer wg.Done()
			_, ok := l.reserve(tcpAddr("192.0.2.1", port))
			accepted <- ok
		}(6000 + i)
	}
	wg.Wait()
	close(accepted)
	got := 0
	for ok := range accepted {
		if ok {
			got++
		}
	}
	if got != cap {
		t.Fatalf("accepted %d concurrent reserves, want exactly the cap %d", got, cap)
	}
}
