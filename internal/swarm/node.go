package swarm

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"sync"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
	"github.com/Karnchoudhary-99/p2p-share/internal/peer"
	"github.com/Karnchoudhary-99/p2p-share/internal/store"
)

// HandshakeTimeout bounds the handshake exchange on a fresh
// connection, in either direction, so a silent or hostile peer cannot
// hold a goroutine (or a dial) open forever.
const HandshakeTimeout = 10 * time.Second

// DefaultKeepAliveInterval is how often an otherwise idle
// connection sends a keep-alive frame. Receivers skip keep-alives,
// but the frame proves the peer is alive: without it, a healthy
// peer that simply has nothing to say (a seeder whose pieces nobody
// currently needs, say) looks exactly like a stalled one and is
// dropped by the download silence timeout, and middleboxes are
// free to reap the idle connection in the meantime.
const DefaultKeepAliveInterval = 30 * time.Second

// maxMetadataPerConn bounds manifest servings on one connection.
// One is the honest case (a magnet leecher fetching metadata once);
// a small allowance covers a client retrying after a garbled read.
const maxMetadataPerConn = 4

// Node is one participant in one swarm: a manifest, the store of
// pieces held for it, and the set of live peer connections. The same
// Node both serves pieces to peers that connect to it (Serve /
// HandleConn) and downloads missing pieces from peers it dials
// (Download); every piece it acquires, by either route, is announced
// with a have to all other connected peers.
//
// Upload slots are allocated tit-for-tat: every RechokeInterval the
// interested peers are ranked by recent throughput and only the top
// few (plus one rotating optimistic peer) stay unchoked. Requests
// from choked peers are ignored, per the wire protocol. In a swarm
// smaller than the slot count this changes nothing — everyone
// interested is unchoked as soon as they ask.
type Node struct {
	m    *manifest.Manifest
	st   *store.Store
	id   peer.PeerID
	root [peer.RootHashLength]byte
	// manifestJSON is the encoded manifest served to peers that
	// only have a magnet link (metadata request). Encoded once:
	// the manifest never changes for a node's lifetime.
	manifestJSON []byte

	mu    sync.Mutex
	peers map[*peer.Conn]*connState
	// Lifetime transfer totals, kept after peers disconnect so a
	// finished download can still report what it cost.
	totalUp   int64
	totalDown int64
	// Download-scheduling counters (see DownloadOptions):
	// requests that timed out and freed their piece, endgame
	// duplicate requests issued, and cancels sent to withdraw
	// requests that lost the race or were re-issued.
	requestsTimedOut  int64
	endgameDuplicates int64
	cancelsSent       int64
	// Web-seed accounting: pieces/bytes landed from HTTP seeds and
	// per-seed fetch failures (a failure is not fatal — the next
	// seed or a peer covers the piece — but it is worth reporting).
	webSeedPieces   int64
	webSeedBytes    int64
	webSeedFailures int64
	// Block accounting: blocks served to peers that asked by range
	// and new blocks accepted into partial assemblies. Whole-piece
	// transfers count in neither; Uploaded/Downloaded count the
	// bytes of both.
	blocksServed   int64
	blocksReceived int64
	// Partial-resume accounting: blocks loaded from persisted
	// partials at download start (traffic this run did not have
	// to re-fetch) and partial saves that failed (counted, never
	// fatal — see download.persistBlock).
	blocksResumed       int64
	partialSaveFailures int64

	// keepAliveInterval is read at register time; see
	// ConfigureKeepAlive.
	keepAliveInterval time.Duration

	// Peer-exchange state (see pex.go): our own advertised listen
	// address, whether gossip is enabled, the bounded registry of
	// known peer addresses with last-seen times, and counters.
	advertiseAddr string
	pexEnabled    bool
	knownPeers    map[string]time.Time
	pexSent       int64 // gossip messages sent
	pexReceived   int64 // gossip messages received (valid ones)
	pexLearned    int64 // addresses learned that were new
	pexDialed     int64 // download dials made to gossiped addresses

	// upLimit/downLimit cap sustained transfer rates; nil means
	// unlimited. Guarded by mu; waiters snapshot the pointer so
	// reconfiguring never disturbs a wait already in progress.
	upLimit   *rateLimiter
	downLimit *rateLimiter

	choker *choker
	// chokeRefs counts the Serve/Download/HandleConn calls keeping
	// the rechoke loop alive; chokeStop stops it at zero.
	chokeRefs int
	chokeStop chan struct{}

	// acquired is signalled (non-blocking) whenever a new piece is
	// stored, so a running Download can notice completion arriving
	// over an inbound connection instead of its own dialled peers.
	acquired chan struct{}

	// inbound caps simultaneous inbound connections (see
	// limits.go). It has its own mutex: reservations happen on
	// the accept path, before a connection joins peers.
	inbound *connLimiter

	// blocked is the operator's IP blocklist guard (see
	// blocklist.go), checked before the handshake in both
	// directions.
	blocked blockGuard

	// bans is the registry of addresses caught sending corrupt
	// data (see banlist.go), likewise checked before the
	// handshake in both directions.
	bans peerBans
}

// connState is the Node's view of one live connection for choking
// and accounting. Connections start choked and not interested, as
// the protocol specifies; the choker lifts the choke.
type connState struct {
	interested bool
	choked     bool
	transfer   peerTransfer
	// done stops this connection's keep-alive goroutine.
	done chan struct{}
}

// New creates a Node for manifest m backed by store st, which must
// hold pieces for the same manifest. The node gets a fresh random
// peer ID.
func New(m *manifest.Manifest, st *store.Store) (*Node, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	if st.Manifest().RootHash != m.RootHash {
		return nil, errors.New("store and manifest describe different files")
	}
	root, err := peer.RootHashFromHex(m.RootHash)
	if err != nil {
		return nil, err
	}
	id, err := peer.NewPeerID()
	if err != nil {
		return nil, err
	}
	manifestJSON, err := m.Encode()
	if err != nil {
		return nil, err
	}
	return &Node{m: m, st: st, id: id, root: root, manifestJSON: manifestJSON,
		peers:             make(map[*peer.Conn]*connState),
		pexEnabled:        true,
		knownPeers:        make(map[string]time.Time),
		keepAliveInterval: DefaultKeepAliveInterval,
		choker:            newChoker(ChokeConfig{}),
		acquired:          make(chan struct{}, 1),
		inbound:           newConnLimiter(ConnectionLimits{}),
		bans:              peerBans{duration: DefaultBanDuration}}, nil
}

// ConfigureChoking replaces the tit-for-tat policy parameters.
// Zero fields fall back to the defaults. Call before Serve or
// Download; reconfiguring mid-flight is safe but only takes effect
// from the next rechoke round.
func (n *Node) ConfigureChoking(cfg ChokeConfig) {
	n.mu.Lock()
	n.choker.cfg = cfg.withDefaults()
	n.mu.Unlock()
}

// ConfigureBandwidth caps sustained upload and download rates in
// bytes per second; zero or negative means unlimited in that
// direction. The burst allowance is one piece or one second of
// rate, whichever is larger, so a single piece is never split or
// delayed by a burst smaller than itself — pacing applies between
// pieces. Call before Serve or Download; reconfiguring mid-flight
// replaces the buckets (a fresh burst) from that moment.
func (n *Node) ConfigureBandwidth(upload, download int64) {
	burst := func(rate int64) int64 {
		if n.m.PieceSize > rate {
			return n.m.PieceSize
		}
		return rate
	}
	n.mu.Lock()
	n.upLimit = newRateLimiter(upload, burst(upload))
	n.downLimit = newRateLimiter(download, burst(download))
	n.mu.Unlock()
}

// waitUpload / waitDownload pace one transfer of n bytes against
// the configured cap, if any.
func (n *Node) waitUpload(ctx context.Context, bytes int) error {
	n.mu.Lock()
	l := n.upLimit
	n.mu.Unlock()
	return l.wait(ctx, bytes)
}

func (n *Node) waitDownload(ctx context.Context, bytes int) error {
	n.mu.Lock()
	l := n.downLimit
	n.mu.Unlock()
	return l.wait(ctx, bytes)
}

// ID is this node's peer ID for the session.
func (n *Node) ID() peer.PeerID { return n.id }

// Manifest is the file this node is sharing.
func (n *Node) Manifest() *manifest.Manifest { return n.m }

// Store is where this node's pieces live.
func (n *Node) Store() *store.Store { return n.st }

// PeerCount is how many peer connections are live right now.
func (n *Node) PeerCount() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return len(n.peers)
}

// PeerStats is one live connection's transfer accounting.
type PeerStats struct {
	Addr       string
	Uploaded   int64   // piece bytes sent to this peer
	Downloaded int64   // piece bytes received from this peer
	UpRate     float64 // recent bytes/sec, choker's rate window
	DownRate   float64
	Interested bool // peer wants pieces we hold
	Choked     bool // we are not serving this peer right now
}

// Stats is a point-in-time snapshot of the node's transfers.
// Uploaded/Downloaded are lifetime totals across every connection
// the node has had; Peers breaks down the connections live now.
type Stats struct {
	Uploaded   int64
	Downloaded int64
	// RequestsTimedOut counts piece requests freed by
	// RequestTimeout, EndgameDuplicates duplicate requests issued
	// in endgame mode, CancelsSent cancel messages withdrawing
	// requests that lost the endgame race or were re-issued.
	RequestsTimedOut  int64
	EndgameDuplicates int64
	CancelsSent       int64
	// WebSeedPieces/WebSeedBytes count what HTTP web seeds
	// contributed (new pieces only for the count; bytes include a
	// copy that lost the race to a peer). WebSeedFailures counts
	// individual seed fetch failures.
	WebSeedPieces   int64
	WebSeedBytes    int64
	WebSeedFailures int64
	// BlocksServed/BlocksReceived count block-level transfers
	// (see docs/block-requests.md): ranges served to block-capable
	// peers, and new blocks folded into partial pieces. Duplicate
	// blocks are not counted as received. BlocksResumed counts
	// blocks loaded from persisted partials at download start
	// (see docs/partial-resume.md); PartialSaveFailures counts
	// partial saves that failed without stopping the download.
	BlocksServed        int64
	BlocksReceived      int64
	BlocksResumed       int64
	PartialSaveFailures int64
	// UploadLimit/DownloadLimit are the configured caps in
	// bytes/sec (0 = unlimited). ThrottleWaits counts transfers
	// the caps made sleep, ThrottleWait their total scheduled
	// sleep across both directions.
	UploadLimit   int64
	DownloadLimit int64
	ThrottleWaits int64
	ThrottleWait  time.Duration
	// Peer-exchange accounting: gossip messages sent/received,
	// addresses learned that were new, and download dials made to
	// gossiped addresses. KnownPeers is the registry size now.
	PeerExchangeSent     int64
	PeerExchangeReceived int64
	PeerExchangeLearned  int64
	PeerExchangeDialed   int64
	KnownPeers           int
	// InboundConnections is how many inbound slots are occupied
	// right now (handshaking connections included);
	// MaxInbound/MaxInboundPerIP are the effective caps (0 = no
	// cap); InboundRefused counts connections turned away by the
	// caps over the node's lifetime.
	InboundConnections int
	MaxInbound         int
	MaxInboundPerIP    int
	InboundRefused     int64
	// BlocklistEntries is how many entries the configured IP
	// blocklist carries (0 = none configured);
	// BlockedInbound/BlockedOutbound count connections and dials
	// it has refused over the node's lifetime.
	BlocklistEntries int64
	BlockedInbound   int64
	BlockedOutbound  int64
	// ActiveBans is how many addresses are banned right now for
	// sending corrupt data; PeersBanned counts bans imposed
	// over the node's lifetime, and BannedInbound/
	// BannedOutbound count connections and dials the bans have
	// refused (see banlist.go).
	ActiveBans     int64
	PeersBanned    int64
	BannedInbound  int64
	BannedOutbound int64
	Peers          []PeerStats
}

// Stats snapshots transfer totals and per-peer state.
func (n *Node) Stats() Stats {
	now := time.Now()
	n.mu.Lock()
	defer n.mu.Unlock()
	upRate, upWaits, upWait := n.upLimit.snapshot()
	downRate, downWaits, downWait := n.downLimit.snapshot()
	inboundLive, inboundLimits, inboundRefused := n.inbound.snapshot()
	blockEntries, blockedIn, blockedOut := n.blocked.snapshot()
	activeBans, peersBanned, bannedIn, bannedOut := n.bans.snapshot(now)
	s := Stats{Uploaded: n.totalUp, Downloaded: n.totalDown,
		UploadLimit: upRate, DownloadLimit: downRate,
		ThrottleWaits:        upWaits + downWaits,
		ThrottleWait:         upWait + downWait,
		RequestsTimedOut:     n.requestsTimedOut,
		EndgameDuplicates:    n.endgameDuplicates,
		CancelsSent:          n.cancelsSent,
		WebSeedPieces:        n.webSeedPieces,
		WebSeedBytes:         n.webSeedBytes,
		WebSeedFailures:      n.webSeedFailures,
		BlocksServed:         n.blocksServed,
		BlocksReceived:       n.blocksReceived,
		BlocksResumed:        n.blocksResumed,
		PartialSaveFailures:  n.partialSaveFailures,
		PeerExchangeSent:     n.pexSent,
		PeerExchangeReceived: n.pexReceived,
		PeerExchangeLearned:  n.pexLearned,
		PeerExchangeDialed:   n.pexDialed,
		KnownPeers:           len(n.knownPeers),
		InboundConnections:   inboundLive,
		MaxInbound:           inboundLimits.MaxInbound,
		MaxInboundPerIP:      inboundLimits.MaxInboundPerIP,
		InboundRefused:       inboundRefused,
		BlocklistEntries:     blockEntries,
		BlockedInbound:       blockedIn,
		BlockedOutbound:      blockedOut,
		ActiveBans:           activeBans,
		PeersBanned:          peersBanned,
		BannedInbound:        bannedIn,
		BannedOutbound:       bannedOut}
	for c, st := range n.peers {
		s.Peers = append(s.Peers, PeerStats{
			Addr:       c.RemoteAddr().String(),
			Uploaded:   st.transfer.up.total,
			Downloaded: st.transfer.down.total,
			UpRate:     st.transfer.up.rate(now, n.choker.cfg.RateWindow),
			DownRate:   st.transfer.down.rate(now, n.choker.cfg.RateWindow),
			Interested: st.interested,
			Choked:     st.choked,
		})
	}
	// Map iteration order is random; sort so callers printing
	// stats see a stable list between snapshots.
	sort.Slice(s.Peers, func(i, j int) bool { return s.Peers[i].Addr < s.Peers[j].Addr })
	return s
}

// ConfigureConnectionLimits replaces the inbound connection caps
// (see ConnectionLimits). Safe to call while serving: live
// connections are never dropped, only new arrivals are judged
// against the new caps.
func (n *Node) ConfigureConnectionLimits(limits ConnectionLimits) {
	n.inbound.configure(limits)
}

// ConfigureKeepAlive sets how often idle connections send a
// keep-alive frame. Zero or negative disables keep-alives. It
// applies to connections registered after the call; call before
// Serve or Download.
func (n *Node) ConfigureKeepAlive(interval time.Duration) {
	n.mu.Lock()
	n.keepAliveInterval = interval
	n.mu.Unlock()
}

func (n *Node) register(c *peer.Conn) {
	n.mu.Lock()
	st := &connState{choked: true, done: make(chan struct{})}
	n.peers[c] = st
	interval := n.keepAliveInterval
	n.mu.Unlock()
	if interval > 0 {
		go keepAliveLoop(c, interval, st.done)
	}
}

// keepAliveLoop sends a keep-alive frame every interval until done
// closes. A failed send ends the loop: the connection is going
// away and its own receive loop will report the error.
func keepAliveLoop(c *peer.Conn, interval time.Duration, done <-chan struct{}) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			if err := c.SendKeepAlive(); err != nil {
				return
			}
		}
	}
}

func (n *Node) unregister(c *peer.Conn) {
	n.mu.Lock()
	if st, ok := n.peers[c]; ok {
		close(st.done)
		delete(n.peers, c)
	}
	n.mu.Unlock()
	// A departed peer may have held a merit or optimistic slot;
	// re-rank now so the slot is not idle until the next tick.
	n.rechoke(time.Now())
}

// setInterested records a peer's announced interest. A peer becoming
// interested triggers an immediate rechoke, so in a small swarm it
// is unchoked at once instead of waiting for the next tick.
func (n *Node) setInterested(c *peer.Conn, interested bool) {
	n.mu.Lock()
	st, ok := n.peers[c]
	changed := ok && st.interested != interested
	if ok {
		st.interested = interested
	}
	n.mu.Unlock()
	if changed && interested {
		n.rechoke(time.Now())
	}
}

// recordUpload / recordDownload account piece bytes against a
// connection and the node's lifetime totals.
func (n *Node) recordUpload(c *peer.Conn, bytes int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.totalUp += int64(bytes)
	if st, ok := n.peers[c]; ok {
		st.transfer.up.add(time.Now(), int64(bytes))
	}
}

func (n *Node) recordDownload(c *peer.Conn, bytes int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.totalDown += int64(bytes)
	if st, ok := n.peers[c]; ok {
		st.transfer.down.add(time.Now(), int64(bytes))
	}
}

// recordWebSeedPiece accounts one piece landed from a web seed.
// Bytes also join the lifetime downloaded total, so a mixed
// peer+seed download reports one honest number.
func (n *Node) recordWebSeedPiece(bytes int, isNew bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.totalDown += int64(bytes)
	n.webSeedBytes += int64(bytes)
	if isNew {
		n.webSeedPieces++
	}
}

func (n *Node) recordWebSeedFailure() {
	n.mu.Lock()
	n.webSeedFailures++
	n.mu.Unlock()
}

func (n *Node) recordRequestTimeout() {
	n.mu.Lock()
	n.requestsTimedOut++
	n.mu.Unlock()
}

func (n *Node) recordEndgameDuplicate() {
	n.mu.Lock()
	n.endgameDuplicates++
	n.mu.Unlock()
}

func (n *Node) recordCancelSent() {
	n.mu.Lock()
	n.cancelsSent++
	n.mu.Unlock()
}

func (n *Node) recordBlockServed() {
	n.mu.Lock()
	n.blocksServed++
	n.mu.Unlock()
}

func (n *Node) recordBlockReceived() {
	n.mu.Lock()
	n.blocksReceived++
	n.mu.Unlock()
}

func (n *Node) recordBlocksResumed(count int64) {
	n.mu.Lock()
	n.blocksResumed += count
	n.mu.Unlock()
}

func (n *Node) recordPartialSaveFailure() {
	n.mu.Lock()
	n.partialSaveFailures++
	n.mu.Unlock()
}

// rechoke re-ranks interested peers and sends choke/unchoke for
// every connection whose state changes. Ranking rate is download
// throughput while we still need pieces (tit-for-tat), upload
// throughput once we are a seeder. Sends happen outside the mutex: a
// stuck peer must not block bookkeeping for the rest.
func (n *Node) rechoke(now time.Time) {
	n.mu.Lock()
	seeding := n.st.Complete()
	cands := make([]chokeCandidate, 0, len(n.peers))
	for c, st := range n.peers {
		rate := st.transfer.down.rate(now, n.choker.cfg.RateWindow)
		if seeding {
			rate = st.transfer.up.rate(now, n.choker.cfg.RateWindow)
		}
		cands = append(cands, chokeCandidate{
			conn: c, interested: st.interested,
			unchoked: !st.choked, rate: rate,
		})
	}
	unchoke := n.choker.decide(now, cands)
	type transition struct {
		c       *peer.Conn
		unchoke bool
	}
	var sends []transition
	for c, st := range n.peers {
		want := unchoke[c]
		if want == !st.choked {
			continue
		}
		st.choked = !want
		sends = append(sends, transition{c, want})
	}
	n.mu.Unlock()
	for _, s := range sends {
		if s.unchoke {
			_ = s.c.SendUnchoke()
		} else {
			_ = s.c.SendChoke()
		}
	}
}

// acquireChokeLoop keeps the periodic rechoke loop running while any
// of Serve, Download or HandleConn is active, and returns the
// release func. Event-driven rechokes (interest, disconnect) cover
// small swarms; the loop exists to re-rank rates and rotate the
// optimistic slot in larger ones.
func (n *Node) acquireChokeLoop() (release func()) {
	n.mu.Lock()
	n.chokeRefs++
	if n.chokeRefs == 1 {
		stop := make(chan struct{})
		n.chokeStop = stop
		go func() {
			ticker := time.NewTicker(n.choker.cfg.RechokeInterval)
			defer ticker.Stop()
			for {
				select {
				case <-stop:
					return
				case now := <-ticker.C:
					n.rechoke(now)
				}
			}
		}()
	}
	n.mu.Unlock()
	return func() {
		n.mu.Lock()
		n.chokeRefs--
		if n.chokeRefs == 0 && n.chokeStop != nil {
			close(n.chokeStop)
			n.chokeStop = nil
		}
		n.mu.Unlock()
	}
}

// broadcastHave tells every connected peer except `except` (the peer
// the piece came from, which obviously has it) that we now hold piece
// index. Send failures are ignored: a dead peer's own receive loop
// will notice and unregister it.
func (n *Node) broadcastHave(index int, except *peer.Conn) {
	n.mu.Lock()
	targets := make([]*peer.Conn, 0, len(n.peers))
	for c := range n.peers {
		if c != except {
			targets = append(targets, c)
		}
	}
	n.mu.Unlock()
	for _, c := range targets {
		_ = c.SendHave(index)
	}
}

// Serve accepts peer connections on ln until ctx is cancelled or the
// listener fails. Each connection is handled in its own goroutine; a
// misbehaving peer only ever loses its own connection. Serve returns
// ctx.Err() on a clean shutdown.
func (n *Node) Serve(ctx context.Context, ln net.Listener) error {
	stop := context.AfterFunc(ctx, func() { ln.Close() })
	defer stop()
	for {
		raw, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("accept: %w", err)
		}
		go func() { _ = n.HandleConn(ctx, raw) }()
	}
}

// HandleConn runs one inbound peer connection to completion: handshake,
// bitfield, then a receive loop serving piece requests and accepting
// pieces the peer sends us. The peer starts choked; the tit-for-tat
// choker unchokes it once it announces interest and earns a slot. It
// returns when the peer disconnects, violates the protocol, or ctx
// is cancelled (which closes the connection). The connection is
// always closed on return.
//
// The inbound slot is reserved before the handshake, so a client
// that connects and stays silent still occupies (and is bounded
// by) the caps; a connection over the cap is closed unhandshaken
// and HandleConn returns ErrTooManyInboundConnections.
//
// A blocklisted remote address is refused even earlier — before
// the slot reservation, so blocked arrivals cannot crowd honest
// peers out of the caps — and HandleConn returns ErrPeerBlocked.
func (n *Node) HandleConn(ctx context.Context, raw net.Conn) error {
	if n.blocked.refuseInbound(raw.RemoteAddr()) {
		raw.Close()
		return ErrPeerBlocked
	}
	// A banned address is refused at the same point, before the
	// slot reservation and the handshake: it learns nothing and
	// crowds nobody out.
	if n.bans.refuseInbound(raw.RemoteAddr(), time.Now()) {
		raw.Close()
		return ErrPeerBanned
	}
	release, ok := n.inbound.reserve(raw.RemoteAddr())
	if !ok {
		raw.Close()
		return ErrTooManyInboundConnections
	}
	defer release()
	c, err := peer.ExchangeHandshake(raw, n.root, n.id, HandshakeTimeout)
	if err != nil {
		return err
	}
	return n.handleConn(ctx, c, "")
}

// Connect dials the peer at addr and runs the same connection loop
// as HandleConn: bitfield, peer-exchange gossip, serving requests
// and accepting pieces until the peer disconnects or ctx ends.
// It is how a seeder joins an existing swarm outbound — through
// NAT or a firewall that blocks inbound — and how seeders find
// each other: each side gossips its advertised address and known
// peers, so one Connect can teach both nodes about the whole
// swarm. A downloading node should use Download instead, which
// also schedules piece requests.
func (n *Node) Connect(ctx context.Context, addr string) error {
	// A blocklisted peer is never dialled (IP literal) and never
	// handshaken (hostname that resolved into a blocked network).
	if n.blocked.refuseOutboundHostPort(addr) {
		return fmt.Errorf("connect %s: %w", addr, ErrPeerBlocked)
	}
	// A banned peer is likewise never dialled (IP literal) and
	// never handshaken (hostname that resolved to the banned
	// address).
	if n.bans.refuseOutboundHostPort(addr, time.Now()) {
		return fmt.Errorf("connect %s: %w", addr, ErrPeerBanned)
	}
	dialer := net.Dialer{Timeout: HandshakeTimeout}
	raw, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	if n.blocked.refuseOutboundAddr(raw.RemoteAddr()) {
		raw.Close()
		return fmt.Errorf("connect %s: %w", addr, ErrPeerBlocked)
	}
	if n.bans.refuseOutboundAddr(raw.RemoteAddr(), time.Now()) {
		raw.Close()
		return fmt.Errorf("connect %s: %w", addr, ErrPeerBanned)
	}
	c, err := peer.ExchangeHandshake(raw, n.root, n.id, HandshakeTimeout)
	if err != nil {
		return err
	}
	return n.handleConn(ctx, c, addr)
}

// handleConn is the shared loop for inbound (HandleConn) and
// outbound (Connect) connections. dialAddr is the address we
// dialled, "" for inbound: it is remembered as a known peer and
// excluded from the gossip snapshot sent back to that peer.
func (n *Node) handleConn(ctx context.Context, c *peer.Conn, dialAddr string) error {
	defer c.Close()
	// Cancelling ctx must unblock Recv, which has no deadline of its
	// own on the serving side.
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()

	release := n.acquireChokeLoop()
	defer release()
	n.register(c)
	defer n.unregister(c)

	if err := c.SendBitfield(n.st.Bitfield()); err != nil {
		return err
	}
	// Gossip what we know — our advertised address and known
	// peers — then remember a dialled peer as known and pass it on
	// to our other connections. Inbound peers advertise themselves
	// the same way when their snapshot arrives.
	n.sendPeerExchange(c, dialAddr)
	if dialAddr != "" {
		n.learnPeers([]string{dialAddr}, c)
	}

	session := peer.NewSession(len(n.m.Pieces))
	metadataServed := 0
	peerExchangeSeen := 0
	for {
		msg, err := c.Recv()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		switch msg.Type {
		case peer.MsgBitfield, peer.MsgHave, peer.MsgChoke, peer.MsgUnchoke,
			peer.MsgInterested, peer.MsgNotInterested:
			if _, err := session.Apply(msg); err != nil {
				return err
			}
			if msg.Type == peer.MsgInterested || msg.Type == peer.MsgNotInterested {
				n.setInterested(c, session.RemoteInterested)
			}
		case peer.MsgRequest:
			index, err := msg.Index()
			if err != nil {
				return err
			}
			if err := n.servePiece(ctx, c, index); err != nil {
				return err
			}
		case peer.MsgBlockRequest:
			r, err := msg.BlockRange()
			if err != nil {
				return err
			}
			if err := n.serveBlock(ctx, c, r); err != nil {
				return err
			}
		case peer.MsgBlock:
			// A serving node that is not downloading has no partial
			// assembly to fold a block into, and accepting blocks
			// unsolicited would let a peer force piece-sized
			// allocations. Validate the shape and ignore the data;
			// whole pieces are how a peer gives us content here.
			if _, _, _, err := msg.BlockData(); err != nil {
				return err
			}
		case peer.MsgPiece:
			index, data, err := msg.PieceData()
			if err != nil {
				return err
			}
			if err := n.acceptPiece(ctx, c, index, data); err != nil {
				return err
			}
		case peer.MsgMetadataRequest:
			// A magnet-link leecher needs the manifest before it
			// can ask for pieces, so this is served regardless of
			// choke state — but only a few times per connection:
			// the manifest is the largest thing we send unsolicited
			// by piece accounting, and re-asking in a loop is an
			// amplification trick, not a download.
			if err := msg.CheckNoPayload(); err != nil {
				return err
			}
			metadataServed++
			if metadataServed > maxMetadataPerConn {
				return fmt.Errorf("peer %s exceeded %d metadata requests", c.RemoteAddr(), maxMetadataPerConn)
			}
			if err := n.waitUpload(ctx, len(n.manifestJSON)); err != nil {
				return err
			}
			if err := c.SendMetadata(n.manifestJSON); err != nil {
				return err
			}
			n.recordUpload(c, len(n.manifestJSON))
		case peer.MsgPeerExchange:
			peerExchangeSeen++
			if peerExchangeSeen > maxPeerExchangePerConn {
				return fmt.Errorf("peer %s exceeded %d peer-exchange messages", c.RemoteAddr(), maxPeerExchangePerConn)
			}
			// Learn and re-gossip. A serving node does not dial
			// gossiped addresses itself — that is Download's job —
			// but remembering them lets it introduce newcomers to
			// the rest of the swarm.
			if _, err := n.handlePeerExchange(msg, c); err != nil {
				return err
			}
		case peer.MsgCancel:
			// Requests are served synchronously in this loop, so by
			// the time a cancel arrives the piece is already sent
			// (or was never held). Validate the shape and move on;
			// the receiver discards a piece it no longer needs. A
			// whole-piece cancel also withdraws any block requests
			// for that piece.
			if _, err := msg.Index(); err != nil {
				return err
			}
		case peer.MsgBlockCancel:
			if _, err := msg.BlockRange(); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unexpected %s message", msg.Type)
		}
	}
}

// servePiece answers one request. Asking for a piece we do not hold —
// or outside the manifest — is not a protocol violation worth
// disconnecting over (the requester's view of our bitfield may be
// stale); the request is simply not answered, and the requester's
// peer timeout eventually frees it to ask someone else. A stored
// piece that fails re-verification is never served. Requests from a
// peer we are choking are likewise ignored: the choke message
// already told it not to ask, and answering would defeat tit-for-tat.
func (n *Node) servePiece(ctx context.Context, c *peer.Conn, index int) error {
	n.mu.Lock()
	st, known := n.peers[c]
	choked := known && st.choked
	n.mu.Unlock()
	if choked {
		return nil
	}
	if index < 0 || index >= len(n.m.Pieces) || !n.st.Has(index) {
		return nil
	}
	data, err := n.st.Get(index)
	if err != nil {
		return nil // corrupt on disk: behave as if not held
	}
	// Pace before sending: the upload cap is a cap on bytes put on
	// the wire, so the wait must precede the send, not follow it.
	if err := n.waitUpload(ctx, len(data)); err != nil {
		return err
	}
	if err := c.SendPiece(index, data); err != nil {
		return err
	}
	n.recordUpload(c, len(data))
	return nil
}

// serveBlock answers one block request: the range-checked slice of
// a held piece, read through the store's verified-range path so a
// corrupt-on-disk piece is never served in part either. The same
// ignore-don't-punish rules as servePiece apply: choked peers,
// unheld pieces and ranges outside the piece are simply not
// answered (the requester's view may be stale); only a malformed
// payload, rejected by the parser before this is called, drops the
// connection.
func (n *Node) serveBlock(ctx context.Context, c *peer.Conn, r peer.BlockRequest) error {
	n.mu.Lock()
	st, known := n.peers[c]
	choked := known && st.choked
	n.mu.Unlock()
	if choked {
		return nil
	}
	if r.Index < 0 || r.Index >= len(n.m.Pieces) || !n.st.Has(r.Index) {
		return nil
	}
	data, err := n.st.GetRange(r.Index, r.Begin, r.Length)
	if err != nil {
		return nil // out of range or corrupt on disk: behave as if not held
	}
	if err := n.waitUpload(ctx, len(data)); err != nil {
		return err
	}
	if err := c.SendBlock(r.Index, r.Begin, data); err != nil {
		return err
	}
	n.recordUpload(c, len(data))
	n.recordBlockServed()
	return nil
}

// acceptPiece stores a piece a peer sent us, solicited or not. The
// store hash-verifies before writing, so a corrupt piece is never
// stored; the sender is disconnected, since it either does not hold
// what it claims or is not speaking for this manifest. A newly
// acquired piece is announced to every other peer.
func (n *Node) acceptPiece(ctx context.Context, from *peer.Conn, index int, data []byte) error {
	// Verify before pacing: a corrupt piece earns its sender a
	// disconnect, not a share of the download budget. The bytes
	// are already on our side of the wire, so the wait paces what
	// we do next — storing, announcing, and (via the request
	// pipeline) asking for more.
	if !n.m.VerifyPiece(index, data) {
		return n.rejectCorruptPiece(from, index)
	}
	if err := n.waitDownload(ctx, len(data)); err != nil {
		return err
	}
	had := n.st.Has(index)
	if err := n.st.Put(index, data); err != nil {
		return fmt.Errorf("reject piece %d from %s: %w", index, from.RemoteAddr(), err)
	}
	n.recordDownload(from, len(data))
	if !had {
		n.broadcastHave(index, from)
		n.notifyAcquired()
	}
	return nil
}

// notifyAcquired wakes a running Download, if any, without blocking
// when nobody is listening.
func (n *Node) notifyAcquired() {
	select {
	case n.acquired <- struct{}{}:
	default:
	}
}
