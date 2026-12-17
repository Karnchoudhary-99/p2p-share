package swarm

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/peer"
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

func banLoopback(t *testing.T, node *Node) {
	t.Helper()
	if !node.bans.recordCorrupt(banAddr("127.0.0.1", 6881), time.Now()) {
		t.Fatal("could not ban loopback for test")
	}
}

func TestBannedInboundRefusedBeforeHandshake(t *testing.T) {
	m, src := fixtureManifest(t, fixtureData(256), 64)
	node := fixtureNode(t, m, src, nil)
	banLoopback(t, node)
	addr := serve(t, node)

	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := readSome(t, c); !errors.Is(err, io.EOF) {
		t.Fatalf("banned connection read err = %v, want EOF (closed unhandshaken)", err)
	}
	if _, _, inbound, _ := node.bans.snapshot(time.Now()); inbound != 1 {
		t.Fatalf("banned inbound refusals = %d, want 1", inbound)
	}
	// Refused before the slot reservation, like the blocklist:
	// banned arrivals must not consume inbound capacity.
	if live, _, _ := node.inbound.snapshot(); live != 0 {
		t.Fatalf("live inbound = %d, want 0 (banned peer took a slot)", live)
	}
}

func TestConnectRefusesBannedPeer(t *testing.T) {
	m, src := fixtureManifest(t, fixtureData(256), 64)
	seeder := fixtureNode(t, m, src, nil)
	addr := serve(t, seeder)

	leecher := fixtureNode(t, m, src, func(int) bool { return false })
	banLoopback(t, leecher)

	// IP literal: refused before dialling.
	if err := leecher.Connect(context.Background(), addr); !errors.Is(err, ErrPeerBanned) {
		t.Fatalf("Connect(banned literal) err = %v, want ErrPeerBanned", err)
	}
	// Hostname resolving to the banned address: dialled, then
	// closed before the handshake.
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	if err := leecher.Connect(context.Background(), net.JoinHostPort("localhost", port)); !errors.Is(err, ErrPeerBanned) {
		t.Fatalf("Connect(localhost to banned) err = %v, want ErrPeerBanned", err)
	}
	if _, _, _, outbound := leecher.bans.snapshot(time.Now()); outbound != 2 {
		t.Fatalf("banned outbound refusals = %d, want 2", outbound)
	}
	if seeder.PeerCount() != 0 {
		t.Fatal("seeder holds a connection from a banned peer")
	}
}

func TestDownloadSkipsBannedPeer(t *testing.T) {
	m, src := fixtureManifest(t, fixtureData(256), 64)
	seeder := fixtureNode(t, m, src, nil)
	addr := serve(t, seeder)

	leecher := fixtureNode(t, m, src, func(int) bool { return false })
	banLoopback(t, leecher)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := leecher.Download(ctx, []string{addr}, DownloadOptions{}); err == nil {
		t.Fatal("download from only a banned peer succeeded")
	}
	if _, _, _, outbound := leecher.bans.snapshot(time.Now()); outbound != 1 {
		t.Fatalf("banned outbound refusals = %d, want 1", outbound)
	}
	if leecher.Store().Complete() {
		t.Fatal("store complete after a refused download")
	}
}

func TestBanClosesCaughtPeersConnectionsOnly(t *testing.T) {
	m, src := fixtureManifest(t, fixtureData(256), 64)
	seeder := fixtureNode(t, m, src, nil)
	addr := serve(t, seeder)

	connect := func(node *Node) chan error {
		if node == nil {
			node = fixtureNode(t, m, src, func(int) bool { return false })
		}
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		done := make(chan error, 1)
		go func() { done <- node.Connect(ctx, addr) }()
		return done
	}
	waitPeers := func(want int) {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for seeder.PeerCount() != want {
			if time.Now().After(deadline) {
				t.Fatalf("seeder peers = %d, want %d", seeder.PeerCount(), want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	caughtNode := fixtureNode(t, m, src, func(int) bool { return false })
	caught := connect(caughtNode)
	waitPeers(1)
	// The seeder-side view of the caught connection.
	seeder.mu.Lock()
	var caughtConn *peer.Conn
	for c := range seeder.peers {
		caughtConn = c
	}
	seeder.mu.Unlock()

	// The caught peer holds a second connection (same node,
	// same peer ID, another socket), and an honest peer behind
	// the same address (here: loopback) connects too.
	caughtSecond := connect(caughtNode)
	honest := connect(nil)
	waitPeers(3)

	if !seeder.banCorruptPeer(caughtConn) {
		t.Fatal("banCorruptPeer did not ban")
	}
	// The caught peer's connection is closed by the caller's
	// error path in production; here the test closes it the
	// same way, and the honest neighbour must survive.
	caughtConn.Close()
	select {
	case <-caught:
	case <-time.After(10 * time.Second):
		t.Fatal("caught connection was not closed")
	}
	select {
	case <-caughtSecond:
	case <-time.After(10 * time.Second):
		t.Fatal("caught peer's second connection was not closed by the ban")
	}
	waitPeers(1)
	select {
	case err := <-honest:
		t.Fatalf("honest same-IP peer was cut by the ban: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	// But a fresh connection from the banned address is refused,
	// whoever it claims to be.
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := readSome(t, c); !errors.Is(err, io.EOF) {
		t.Fatalf("fresh connection from banned IP read err = %v, want EOF", err)
	}
}

func TestCorruptPieceBansSenderDuringDownload(t *testing.T) {
	data := fixtureData(512)
	m, src := fixtureManifest(t, data, 64)
	seeder := fixtureNode(t, m, src, nil)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })

	corrupt := fakePeer(t, m, func(c *peer.Conn, index int) error {
		return c.SendPiece(index, bytes.Repeat([]byte{0xee}, int(m.Pieces[index].Length)))
	})
	// The honest seeder is already connected when the ban lands
	// (same loopback address, different peer ID), so the
	// download still completes; the corrupt sender is banned.
	mustDownload(t, leecher, corrupt, serve(t, seeder))
	assembleAndCheck(t, leecher, data)
	active, banned, _, _ := leecher.bans.snapshot(time.Now())
	if active != 1 || banned != 1 {
		t.Fatalf("bans active=%d imposed=%d, want 1/1", active, banned)
	}
	// A fresh dial to the banned address is refused before the
	// handshake, even though the honest seeder shares it: that
	// is the documented NAT collateral of an IP ban.
	if err := leecher.Connect(context.Background(), corrupt); !errors.Is(err, ErrPeerBanned) {
		t.Fatalf("Connect after ban err = %v, want ErrPeerBanned", err)
	}
}

func TestCorruptUnsolicitedPieceBansSender(t *testing.T) {
	data := fixtureData(256)
	m, src := fixtureManifest(t, data, 64)
	node := fixtureNode(t, m, src, nil)
	addr := serve(t, node)

	// A raw peer handshakes, then pushes a corrupt piece nobody
	// asked for. acceptPiece must ban it, not just drop it.
	raw, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	root, err := peer.RootHashFromHex(m.RootHash)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.NewPeerID()
	if err != nil {
		t.Fatal(err)
	}
	c, err := peer.ExchangeHandshake(raw, root, id, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.SendPiece(0, bytes.Repeat([]byte{0xee}, int(m.Pieces[0].Length))); err != nil {
		t.Fatal(err)
	}
	// The node drops the connection; reading eventually fails.
	_ = raw.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 4096)
	for {
		if _, err := raw.Read(buf); err != nil {
			break
		}
	}
	raw.Close()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if active, _, _, _ := node.bans.snapshot(time.Now()); active == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("corrupt unsolicited piece did not ban the sender")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// And its next connection is refused before the handshake.
	again, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if err := readSome(t, again); !errors.Is(err, io.EOF) {
		t.Fatalf("banned reconnect read err = %v, want EOF", err)
	}
}

func TestOutOfRangePieceDoesNotBan(t *testing.T) {
	data := fixtureData(256)
	m, src := fixtureManifest(t, data, 64)
	node := fixtureNode(t, m, src, nil)
	addr := serve(t, node)

	raw, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	root, _ := peer.RootHashFromHex(m.RootHash)
	id, _ := peer.NewPeerID()
	c, err := peer.ExchangeHandshake(raw, root, id, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	// Index 99 does not exist in this manifest: a confused
	// client, dropped but not banned.
	if err := c.SendPiece(99, []byte("nope")); err != nil {
		t.Fatal(err)
	}
	_ = raw.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, 4096)
	for {
		if _, err := raw.Read(buf); err != nil {
			break
		}
	}
	// Give the node a moment to (not) record a ban.
	time.Sleep(200 * time.Millisecond)
	if active, banned, _, _ := node.bans.snapshot(time.Now()); active != 0 || banned != 0 {
		t.Fatalf("out-of-range piece banned the sender: active=%d imposed=%d", active, banned)
	}
}

func TestBanStats(t *testing.T) {
	m, src := fixtureManifest(t, fixtureData(256), 64)
	node := fixtureNode(t, m, src, nil)
	if s := node.Stats(); s.ActiveBans != 0 || s.PeersBanned != 0 {
		t.Fatalf("fresh node bans active=%d imposed=%d, want 0/0", s.ActiveBans, s.PeersBanned)
	}
	banLoopback(t, node)
	addr := serve(t, node)
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = readSome(t, c)
	if err := node.Connect(context.Background(), addr); !errors.Is(err, ErrPeerBanned) {
		t.Fatalf("Connect err = %v, want ErrPeerBanned", err)
	}
	s := node.Stats()
	if s.ActiveBans != 1 || s.PeersBanned != 1 || s.BannedInbound != 1 || s.BannedOutbound != 1 {
		t.Fatalf("stats bans active=%d imposed=%d in=%d out=%d, want 1/1/1/1",
			s.ActiveBans, s.PeersBanned, s.BannedInbound, s.BannedOutbound)
	}
}

func TestBannedAddressNotLearnedOrGossiped(t *testing.T) {
	m, src := fixtureManifest(t, fixtureData(256), 64)
	node := fixtureNode(t, m, src, nil)

	// Learned while honest, purged when banned.
	fresh := node.learnPeers([]string{"203.0.113.7:6881", "203.0.113.8:6881"}, nil)
	if len(fresh) != 2 {
		t.Fatalf("learned %v, want both addresses", fresh)
	}
	if !node.bans.recordCorrupt(banAddr("203.0.113.7", 6881), time.Now()) {
		t.Fatal("could not ban for test")
	}
	// Direct registry ban (no purge): the gossip view must still
	// exclude the banned address.
	for _, known := range node.KnownPeers() {
		if known == "203.0.113.7:6881" {
			t.Fatal("banned address still in gossip view")
		}
	}
	// And it is not re-learned from fresh gossip.
	if fresh := node.learnPeers([]string{"203.0.113.7:9999"}, nil); len(fresh) != 0 {
		t.Fatalf("re-learned banned address: %v", fresh)
	}
}

func TestBanPurgesKnownPeers(t *testing.T) {
	m, src := fixtureManifest(t, fixtureData(256), 64)
	node := fixtureNode(t, m, src, nil)
	node.learnPeers([]string{"127.0.0.1:6881", "203.0.113.8:6881"}, nil)

	// Ban through a live connection, as production does.
	addr := serve(t, node)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = leecher.Connect(ctx, addr) }()
	deadline := time.Now().Add(10 * time.Second)
	for node.PeerCount() != 1 {
		if time.Now().After(deadline) {
			t.Fatal("leecher never connected")
		}
		time.Sleep(10 * time.Millisecond)
	}
	node.mu.Lock()
	var conn *peer.Conn
	for c := range node.peers {
		conn = c
	}
	node.mu.Unlock()
	if !node.banCorruptPeer(conn) {
		t.Fatal("banCorruptPeer did not ban")
	}
	node.mu.Lock()
	_, stillKnown := node.knownPeers["127.0.0.1:6881"]
	_, otherKnown := node.knownPeers["203.0.113.8:6881"]
	node.mu.Unlock()
	if stillKnown {
		t.Fatal("banned address left in known-peer registry")
	}
	if !otherKnown {
		t.Fatal("unrelated known peer purged by the ban")
	}
}
