package swarm

import (
	"net"
	"testing"
	"time"
)

func banAddr(ip string, port int) *net.TCPAddr {
	return &net.TCPAddr{IP: net.ParseIP(ip), Port: port}
}

func TestPeerBanExpires(t *testing.T) {
	b := peerBans{duration: time.Hour}
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	addr := banAddr("203.0.113.7", 6881)

	if b.refuseInbound(addr, now) {
		t.Fatal("unbanned peer refused inbound")
	}
	if !b.recordCorrupt(addr, now) {
		t.Fatal("recordCorrupt did not ban")
	}
	// The port is not part of the ban: reconnecting from a new
	// port is still the banned address.
	if !b.refuseInbound(banAddr("203.0.113.7", 40000), now.Add(time.Minute)) {
		t.Fatal("banned peer admitted inbound from a new port")
	}
	if !b.refuseOutboundHostPort("203.0.113.7:6881", now.Add(time.Minute)) {
		t.Fatal("banned peer dialled by IP literal")
	}
	if b.refuseOutboundHostPort("peer.example.com:6881", now.Add(time.Minute)) {
		t.Fatal("hostname judged before it resolves")
	}
	if !b.refuseOutboundAddr(addr, now.Add(time.Minute)) {
		t.Fatal("banned peer admitted after dial")
	}
	// A different address is unaffected.
	if b.refuseInbound(banAddr("203.0.113.8", 6881), now.Add(time.Minute)) {
		t.Fatal("neighbour address refused by someone else's ban")
	}
	active, banned, inbound, outbound := b.snapshot(now.Add(time.Minute))
	if active != 1 || banned != 1 || inbound != 1 || outbound != 2 {
		t.Fatalf("snapshot = active %d banned %d in %d out %d, want 1/1/1/2",
			active, banned, inbound, outbound)
	}
	// At expiry the address is welcome again, and the registry
	// forgets it.
	if b.refuseInbound(addr, now.Add(time.Hour)) {
		t.Fatal("peer still banned at expiry")
	}
	if active, _, _, _ := b.snapshot(now.Add(time.Hour)); active != 0 {
		t.Fatalf("active bans after expiry = %d, want 0", active)
	}
}

func TestPeerBanNormalisesAddressForms(t *testing.T) {
	b := peerBans{duration: time.Hour}
	now := time.Now()
	// Caught over an IPv4-mapped IPv6 socket...
	if !b.recordCorrupt(banAddr("::ffff:198.51.100.9", 6881), now) {
		t.Fatal("recordCorrupt did not ban mapped address")
	}
	// ...refused over plain IPv4, and vice versa.
	if !b.refuseInbound(banAddr("198.51.100.9", 6881), now) {
		t.Fatal("mapped-IPv6 ban did not match plain IPv4")
	}
	// A zone does not split one link-local peer into two bans.
	zoned := &net.TCPAddr{IP: net.ParseIP("fe80::1"), Port: 6881, Zone: "eth0"}
	if !b.recordCorrupt(zoned, now) {
		t.Fatal("recordCorrupt did not ban zoned address")
	}
	if !b.refuseOutboundHostPort("[fe80::1]:6881", now) {
		t.Fatal("zoned ban did not match unzoned literal")
	}
}

func TestPeerBanDisabledAndCleared(t *testing.T) {
	now := time.Now()
	addr := banAddr("203.0.113.7", 6881)

	off := peerBans{duration: 0}
	if off.recordCorrupt(addr, now) {
		t.Fatal("disabled banning still banned")
	}
	if off.refuseInbound(addr, now) {
		t.Fatal("disabled banning still refused")
	}

	b := peerBans{duration: time.Hour}
	b.recordCorrupt(addr, now)
	// Switching banning off clears active bans: the operator
	// saying "off" means nobody is banned.
	b.configure(0)
	if b.refuseInbound(addr, now) {
		t.Fatal("ban survived disabling")
	}
	if active, _, _, _ := b.snapshot(now); active != 0 {
		t.Fatalf("active bans after disable = %d, want 0", active)
	}
	// An address with no IP (net.Pipe) cannot be banned: there
	// is nothing stable to refuse next time.
	b.configure(time.Hour)
	if b.recordCorrupt(nil, now) {
		t.Fatal("nil address banned")
	}
}

func TestPeerBanRebanExtendsWithoutDoubleCounting(t *testing.T) {
	b := peerBans{duration: time.Hour}
	now := time.Now()
	addr := banAddr("203.0.113.7", 6881)
	b.recordCorrupt(addr, now)
	// Caught again half an hour later (a connection that was
	// already live when the first ban landed): expiry extends,
	// the lifetime count does not double.
	b.recordCorrupt(addr, now.Add(30*time.Minute))
	if _, banned, _, _ := b.snapshot(now); banned != 1 {
		t.Fatalf("bans imposed = %d, want 1", banned)
	}
	if !b.refuseInbound(addr, now.Add(61*time.Minute)) {
		t.Fatal("extended ban expired on the original schedule")
	}
	if b.refuseInbound(addr, now.Add(91*time.Minute)) {
		t.Fatal("extended ban outlived its extension")
	}
}

func TestPeerBanRegistryIsBounded(t *testing.T) {
	// A day-long ban so none of the staggered entries expires
	// during the fill; this test is about the cap, not expiry.
	b := peerBans{duration: 24 * time.Hour}
	now := time.Now()
	// Fill past the cap with distinct addresses; the registry
	// must stay bounded and keep the freshest bans.
	for i := 0; i < maxBannedPeers+10; i++ {
		ip := net.IPv4(10, byte(i>>16), byte(i>>8), byte(i))
		b.recordCorrupt(&net.TCPAddr{IP: ip, Port: 6881}, now.Add(time.Duration(i)*time.Second))
	}
	active, banned, _, _ := b.snapshot(now.Add(time.Duration(maxBannedPeers+10) * time.Second))
	if active != maxBannedPeers {
		t.Fatalf("active bans = %d, want cap %d", active, maxBannedPeers)
	}
	if banned != maxBannedPeers+10 {
		t.Fatalf("bans imposed = %d, want %d", banned, maxBannedPeers+10)
	}
	// The earliest-expiring bans were the ones evicted.
	if b.refuseInbound(banAddr("10.0.0.0", 6881), now) {
		t.Fatal("oldest ban survived eviction")
	}
	i := maxBannedPeers + 9
	last := net.IPv4(10, byte(i>>16), byte(i>>8), byte(i))
	if !b.refuseInbound(&net.TCPAddr{IP: last, Port: 6881}, now) {
		t.Fatal("freshest ban was evicted")
	}
}
