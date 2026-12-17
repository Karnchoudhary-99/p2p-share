package swarm

import (
	"context"
	"fmt"
	"net"
	"sort"
	"sync"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/peer"
	"github.com/Karnchoudhary-99/p2p-share/internal/store"
	"github.com/Karnchoudhary-99/p2p-share/internal/webseed"
)

// DownloadOptions tunes Download. The zero value is usable: every
// field falls back to its default.
type DownloadOptions struct {
	// MaxInFlightPerPeer caps outstanding requests to one peer, so a
	// slow peer cannot monopolise the missing set and one fast peer
	// cannot be flooded. Default 4.
	MaxInFlightPerPeer int
	// PeerTimeout is how long a peer may stay silent before it is
	// dropped and its in-flight pieces are freed for other peers.
	// Without it, one stalled peer holding the last missing piece
	// would block the download forever. Default 2 minutes.
	PeerTimeout time.Duration
	// RequestTimeout is how long one piece request may go
	// unanswered before the piece is freed for another peer to
	// fetch, even though the slow peer is still connected and
	// talking. The original request is not cancelled at that
	// point — if the slow peer does deliver, the piece is accepted
	// and the duplicate request elsewhere is cancelled instead.
	// Only if nobody delivers within a second RequestTimeout is
	// the request cancelled and re-issued from scratch. This is
	// what stops one slow-but-alive peer from holding the tail of
	// a download hostage. Default 30 seconds.
	RequestTimeout time.Duration
	// NoEndgame disables endgame mode. With endgame on (the
	// default), once every missing piece is already in flight
	// somewhere, idle peers duplicate-request the remaining pieces
	// instead of sitting out the tail; the first copy to arrive
	// wins and the other requests are cancelled. That trades a
	// little duplicate traffic at the very end for not waiting on
	// the single slowest peer. Set this to save that traffic on
	// metered links.
	NoEndgame bool
	// Wanted restricts the download to these piece indexes — a
	// selective download of part of a multi-file manifest (see
	// manifest.Selection). Nil means every piece; an empty (but
	// non-nil) slice means no pieces at all, which completes
	// immediately. Completion, interest, rarest-first picking,
	// endgame and progress all consider only the wanted set:
	// unwanted pieces are never requested, even though boundary
	// pieces shared with unselected files are wanted whole.
	// Pieces already held outside the wanted set are kept and
	// still served to peers.
	Wanted []int
	// WebSeeds are http(s) URLs hosting the logical piece stream
	// (see internal/webseed). Web-seed workers fetch alongside the
	// peers, claiming only pieces no peer is already fetching, so
	// the two sources complement rather than duplicate each other.
	// A download with web seeds but no peers is valid: the seeds
	// alone can complete it. Every fetched piece is hash-verified
	// exactly like a peer's, and a seed that fails a piece is
	// skipped for that piece (the next seed, then the peers, cover
	// it) instead of failing the download.
	WebSeeds []string
	// WebSeedWorkers caps concurrent web-seed fetches across all
	// seeds. Default 4, maximum 32.
	WebSeedWorkers int
	// WebSeedTimeout bounds one web-seed piece request.
	// Default webseed.DefaultTimeout.
	WebSeedTimeout time.Duration
	// MaxPeers caps how many peer addresses one Download will dial
	// in total, counting the starting addresses plus any learned
	// through peer exchange. Peer exchange is how a download grows
	// past its starting peers: connected peers gossip other swarm
	// members' listen addresses, and newly learned ones are dialled
	// (once each — a failed address is never retried within one
	// Download) until this cap. Default 50, maximum 200. Explicit
	// starting addresses are always dialled, even past the cap;
	// the cap only stops gossip from expanding the swarm further.
	// Node.ConfigurePeerExchange(false) disables gossip entirely.
	MaxPeers int
	// BlockSize is the size of the blocks pieces are fetched in
	// from peers that advertised block requests (see
	// docs/block-requests.md). Default 16 KiB, clamped to
	// 1 KiB..128 KiB. Smaller blocks waste less when a peer leaves
	// mid-piece; larger ones mean fewer requests. Peers that did
	// not advertise blocks are always asked whole, whatever this
	// says.
	BlockSize int
	// NoBlocks disables block requests entirely: every peer is
	// asked for whole pieces, as before blocks existed. That
	// forfeits partial-piece progress and cannot fetch a piece
	// larger than the wire payload cap, so it is mainly a
	// debugging / interop escape hatch.
	NoBlocks bool
	// Sequential fetches pieces in index order instead of
	// rarest-first, so the start of the file lands first and a
	// download can be previewed or streamed while the tail is
	// still arriving. It applies to peer requests and web-seed
	// claims alike (both go through the picker). The trade-off
	// is swarm health: sequential leechers all ask for the same
	// pieces in the same order and scarce tail pieces are copied
	// last, so the default stays rarest-first. Endgame,
	// timeouts and selective download are unaffected — wanted
	// pieces are still the only ones requested, just in order.
	Sequential bool
	// NoPartialResume disables partial-piece persistence: blocks
	// of a half-fetched piece are kept in memory only, so an
	// interrupted download re-fetches them next run, and any
	// partials saved by earlier runs are left untouched on disk.
	// The default persists every accepted block to the piece
	// store and resumes from it (see docs/partial-resume.md).
	NoPartialResume bool
	// OnProgress, if set, is called after each newly stored wanted
	// piece with a snapshot of the wanted set (pieces and exact
	// bytes; see Progress). It is called from peer and web-seed
	// goroutines and must be safe for concurrent use.
	OnProgress func(Progress)
}

func (o DownloadOptions) withDefaults() DownloadOptions {
	if o.MaxInFlightPerPeer <= 0 {
		o.MaxInFlightPerPeer = 4
	}
	if o.PeerTimeout <= 0 {
		o.PeerTimeout = 2 * time.Minute
	}
	if o.RequestTimeout <= 0 {
		o.RequestTimeout = 30 * time.Second
	}
	if o.WebSeedWorkers <= 0 {
		o.WebSeedWorkers = 4
	}
	if o.WebSeedWorkers > 32 {
		o.WebSeedWorkers = 32
	}
	if o.MaxPeers <= 0 {
		o.MaxPeers = 50
	}
	if o.MaxPeers > 200 {
		o.MaxPeers = 200
	}
	o.BlockSize = normaliseBlockSize(o.BlockSize)
	return o
}

// strategy is the picker policy these options select.
func (o DownloadOptions) strategy() Strategy {
	if o.Sequential {
		return Sequential
	}
	return RarestFirst
}

// download is the shared state of one Download call: piece
// availability across all dialled peers and which peer each in-flight
// request belongs to. Guarded by mu; peer goroutines hold it only for
// bookkeeping, never across network I/O.
type download struct {
	node *Node
	opts DownloadOptions
	// ctx is the download's cancellable context, kept so peer
	// exchange can spawn dials to newly learned peers mid-flight.
	ctx context.Context
	// attempted is every address this download has dialled or is
	// dialling, normalised where possible: peer exchange never
	// re-dials an address, however often it is gossiped.
	// activePeers counts live peer goroutines; peersDone closes
	// when it reaches zero. Both guarded by mu. Spawning happens
	// only from Download itself or from a live peer goroutine, so
	// the count can never hit zero while a spawn is still coming.
	attempted     map[string]bool
	activePeers   int
	peersDone     chan struct{}
	peersDoneOnce sync.Once
	// wanted is the normalised (sorted, de-duplicated) piece set
	// this download must end up holding; wantedSet is its lookup
	// form. For a full download it is every piece.
	wanted    []int
	wantedSet map[int]bool

	mu     sync.Mutex
	picker *Picker
	// inflight maps a piece to the peers with an active (not yet
	// timed-out) request for it and when each request was sent.
	// Normally one peer per piece; endgame mode deliberately
	// allows several, first arrival wins.
	inflight map[int]map[*dlPeer]time.Time
	peers    map[*dlPeer]struct{}
	// webClaims marks pieces a web-seed worker is fetching, so
	// peers do not duplicate them outside endgame; webFailed marks
	// pieces every seed failed, so workers stop retrying them and
	// leave them to the peers (or to the final error).
	webClaims map[int]bool
	webFailed map[int]bool
	// partials are pieces being assembled from blocks, keyed by
	// piece index. They belong to the download, not to the peer
	// that sent the blocks: a departing peer's blocks stay, and
	// the next peer is asked only for what is still missing.
	// Guarded by mu, like the rest of the bookkeeping.
	partials map[int]*partialPiece
	// persistMu serialises partial-piece saves to the store so a
	// snapshot taken for one block arrival cannot overwrite a
	// newer one from a concurrent arrival.
	persistMu sync.Mutex
	// changed is closed and replaced whenever the claimable set
	// may have grown (a piece arrived, a request was freed), waking
	// web-seed workers waiting for work.
	changed  chan struct{}
	done     chan struct{}
	doneOnce sync.Once
}

// signalChangedLocked wakes web-seed workers. Caller holds d.mu.
func (d *download) signalChangedLocked() {
	if d.changed == nil {
		// A download assembled by hand (tests) may not have
		// initialised the channel; nobody can be waiting on it.
		d.changed = make(chan struct{})
		return
	}
	close(d.changed)
	d.changed = make(chan struct{})
}

// dlPeer is one dialled connection's download state, owned by its
// goroutine except for mine/inflight bookkeeping under download.mu.
type dlPeer struct {
	conn    *peer.Conn
	session *peer.Session
	claimed []bool // pieces this peer says it holds (for availability)
	// mine is every piece with an outstanding request to this
	// peer, active or timed-out-but-not-yet-cancelled. It caps
	// the pipeline: a peer that stopped answering keeps its slots
	// occupied, so it is not fed fresh work it will also sit on.
	mine map[int]bool
	// abandoned marks mine entries whose request timed out, with
	// when. The piece is free for other peers, but this peer may
	// still deliver it; the mark is cleared by arrival, choke,
	// disconnect, or a second timeout that cancels the request.
	abandoned map[int]time.Time
	// wake nudges the peer's loop to refill its request pipeline when
	// pieces are freed elsewhere (another peer choked, dropped, or
	// disconnected). Without it, a peer that went idle because every
	// missing piece was in flight from a now-gone peer would sleep
	// until its silence timeout — a download-wide stall.
	wake chan struct{}
	// pexSeen counts peer-exchange messages from this peer, for
	// the per-connection flood cap. Owned by the peer goroutine.
	pexSeen int
	// Block-mode bookkeeping, guarded by download.mu: blockPieces
	// are the claimed pieces being fetched by range from this
	// peer, requested the block begins outstanding to it per
	// piece, outstandingBlocks their total. The window cap keeps
	// a huge piece from queueing thousands of block requests
	// ahead of cancels on the connection.
	blockPieces       map[int]bool
	requested         map[int]map[int]bool
	outstandingBlocks int
}

// maxOutstandingBlocksPerPeer caps block requests in flight to one
// peer. At the default 16 KiB block size that is 512 KiB of data in
// flight per peer — enough to keep a fast peer busy, small enough
// that a cancel is never stuck behind a piece-sized queue.
const maxOutstandingBlocksPerPeer = 32

func (d *download) signalDone() { d.doneOnce.Do(func() { close(d.done) }) }

// missing lists wanted pieces not yet held — the download's work
// list. Unwanted pieces never appear, so they are never requested
// and never block completion.
func (d *download) missing() []int { return d.node.st.MissingPieces(d.wanted) }

func (d *download) complete() bool { return d.node.st.HasAll(d.wanted) }

func (d *download) have() int { return len(d.wanted) - len(d.missing()) }

// progress snapshots the wanted set in pieces and exact bytes:
// bytes held is the wanted total minus the missing pieces'
// manifest lengths, so the short final piece counts for what it
// is, not a full piece size.
func (d *download) progress() Progress {
	missing := d.missing()
	p := Progress{Have: len(d.wanted) - len(missing), Total: len(d.wanted)}
	for _, i := range d.wanted {
		p.BytesTotal += d.node.m.Pieces[i].Length
	}
	p.BytesHave = p.BytesTotal
	for _, i := range missing {
		p.BytesHave -= d.node.m.Pieces[i].Length
	}
	return p
}

// reportProgress fires OnProgress for a newly stored piece. Every
// arrival path (whole piece, assembled blocks, web seed) goes
// through here so the snapshot semantics cannot drift apart.
// Unwanted pieces (served to others, never requested) do not move
// the wanted set and do not report.
func (d *download) reportProgress(index int) {
	if d.opts.OnProgress != nil && d.wantedSet[index] {
		d.opts.OnProgress(d.progress())
	}
}

// normaliseWanted validates a Wanted option against the manifest
// and returns it sorted and de-duplicated. Nil expands to every
// piece; empty stays empty.
func normaliseWanted(total int, wanted []int) ([]int, error) {
	if wanted == nil {
		all := make([]int, total)
		for i := range all {
			all[i] = i
		}
		return all, nil
	}
	seen := make(map[int]bool, len(wanted))
	out := make([]int, 0, len(wanted))
	for _, i := range wanted {
		if i < 0 || i >= total {
			return nil, fmt.Errorf("wanted piece %d out of range (manifest has %d pieces)", i, total)
		}
		if !seen[i] {
			seen[i] = true
			out = append(out, i)
		}
	}
	sort.Ints(out)
	return out, nil
}

// Download fetches every missing wanted piece (see
// DownloadOptions.Wanted; by default all of them) from the peers at addrs
// (host:port), in parallel, rarest-first, until every wanted
// piece is held. Pieces already held are kept (resume), verified pieces
// are announced to the other peers as they land, and requests from
// dialled peers for pieces we hold are served along the way — a
// leecher uploads what it has, like any swarm member.
//
// The swarm can grow while downloading: peers gossip other members'
// listen addresses (peer exchange), and newly learned addresses are
// dialled once each up to DownloadOptions.MaxPeers, as are addresses
// the node already knew from earlier connections. One starting peer
// is therefore enough to find the rest of the swarm, with no tracker
// or DHT. Gossiped addresses are untrusted hints; a bad one costs
// one failed dial.
//
// A piece is requested from at most one peer at a time, except in
// endgame (see DownloadOptions.NoEndgame), where the last missing
// pieces are duplicate-requested and the first arrival wins. A
// request unanswered for RequestTimeout frees its piece for another
// peer without dropping the slow one. A peer that disconnects,
// stalls past PeerTimeout, or sends a corrupt piece is dropped and
// its in-flight pieces return to the pool for the remaining peers. Download returns an error if every peer is gone
// before completion, or ctx.Err() if ctx is cancelled. Pieces stored
// before a failure stay stored, so calling Download again resumes.
//
// One Download at a time per Node; Serve may run alongside it.
func (n *Node) Download(ctx context.Context, addrs []string, opts DownloadOptions) error {
	wanted, err := normaliseWanted(len(n.m.Pieces), opts.Wanted)
	if err != nil {
		return err
	}
	if n.st.HasAll(wanted) {
		return nil
	}
	opts = opts.withDefaults()
	seeds := make([]*webseed.Client, 0, len(opts.WebSeeds))
	for _, raw := range opts.WebSeeds {
		var seedOpts []webseed.Option
		if opts.WebSeedTimeout > 0 {
			seedOpts = append(seedOpts, webseed.WithTimeout(opts.WebSeedTimeout))
		}
		client, err := webseed.New(raw, n.m, seedOpts...)
		if err != nil {
			return err
		}
		seeds = append(seeds, client)
	}
	if len(addrs) == 0 && len(seeds) == 0 {
		return fmt.Errorf("no peers or web seeds given and %d of %d wanted pieces are missing",
			len(n.st.MissingPieces(wanted)), len(wanted))
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Dialled peers can request pieces from us too; the choker
	// decides which of them we serve while downloading.
	release := n.acquireChokeLoop()
	defer release()

	wantedSet := make(map[int]bool, len(wanted))
	for _, i := range wanted {
		wantedSet[i] = true
	}
	d := &download{
		node:      n,
		opts:      opts,
		ctx:       ctx,
		attempted: make(map[string]bool),
		peersDone: make(chan struct{}),
		wanted:    wanted,
		wantedSet: wantedSet,
		picker:    NewPickerWithStrategy(len(n.m.Pieces), opts.strategy()),
		inflight:  make(map[int]map[*dlPeer]time.Time),
		peers:     make(map[*dlPeer]struct{}),
		webClaims: make(map[int]bool),
		webFailed: make(map[int]bool),
		partials:  make(map[int]*partialPiece),
		changed:   make(chan struct{}),
		done:      make(chan struct{}),
	}
	// Resume half-fetched pieces from blocks an earlier run
	// persisted, before dialling anyone.
	d.preloadPartials()

	// The store can also be completed by inbound connections (Serve
	// running alongside); watch for that so Download does not wait
	// on its own peers for pieces that already arrived.
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-n.acquired:
				if d.complete() {
					d.signalDone()
					return
				}
			}
		}
	}()

	// The request-timeout reaper frees pieces whose requests went
	// unanswered, so a slow-but-connected peer cannot hold the
	// tail hostage until PeerTimeout. It ticks a few times per
	// timeout window, clamped so tiny test timeouts still expire
	// promptly and the default does not spin.
	go func() {
		interval := opts.RequestTimeout / 4
		if interval < 10*time.Millisecond {
			interval = 10 * time.Millisecond
		}
		if interval > time.Second {
			interval = time.Second
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-ticker.C:
				d.expireRequests(now)
			}
		}
	}()

	for _, addr := range addrs {
		d.spawnPeer(addr, false)
	}
	// Addresses remembered from earlier connections are as good a
	// starting point as gossiped ones; dial them too, subject to
	// the same cap. With peer exchange off, only the explicit
	// starting addresses are dialled.
	if n.peerExchangeEnabled() {
		for _, addr := range n.KnownPeers() {
			d.spawnPeer(addr, true)
		}
	}
	d.mu.Lock()
	noneActive := d.activePeers == 0
	d.mu.Unlock()
	if noneActive {
		// No peers at all (web seeds only), or every dial already
		// failed before we got here. The Once guards against the
		// last peer goroutine closing it at the same moment.
		d.peersDoneOnce.Do(func() { close(d.peersDone) })
	}
	peersGone := d.peersDone

	webGone := make(chan struct{})
	if len(seeds) == 0 {
		close(webGone)
	} else {
		var webWG sync.WaitGroup
		workers := opts.WebSeedWorkers
		if workers > len(wanted) {
			workers = len(wanted)
		}
		for i := 0; i < workers; i++ {
			webWG.Add(1)
			go func(start int) {
				defer webWG.Done()
				d.runWebSeedWorker(ctx, seeds, start)
			}(i)
		}
		go func() { webWG.Wait(); close(webGone) }()
	}

	// The download ends when it completes, when ctx is cancelled,
	// or when every source — peers and web seeds alike — is gone
	// with pieces still missing. One source dying never fails a
	// download the other can still finish.
	peersFinished, webFinished := false, false
	for {
		select {
		case <-d.done:
			cancel()
			if peersGone != nil {
				<-peersGone
			}
			if webGone != nil {
				<-webGone
			}
			return nil
		case <-peersGone:
			peersFinished = true
			peersGone = nil
		case <-webGone:
			webFinished = true
			webGone = nil
		case <-ctx.Done():
			cancel()
			if peersGone != nil {
				<-peersGone
			}
			if webGone != nil {
				<-webGone
			}
			return ctx.Err()
		}
		if d.complete() {
			cancel()
			if peersGone != nil {
				<-peersGone
			}
			if webGone != nil {
				<-webGone
			}
			return nil
		}
		if peersFinished && webFinished {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if len(seeds) == 0 {
				return fmt.Errorf("all peers disconnected with %d of %d wanted pieces still missing",
					len(d.missing()), len(d.wanted))
			}
			return fmt.Errorf("all peers and web seeds exhausted with %d of %d wanted pieces still missing",
				len(d.missing()), len(d.wanted))
		}
	}
}

// spawnPeer starts a peer goroutine for addr unless this download
// has already attempted it, the download is finishing, or — for
// peer-exchange addresses — the MaxPeers cap is reached. Explicit
// starting addresses (viaPeerExchange false) ignore the cap.
// It reports whether a goroutine was started.
func (d *download) spawnPeer(addr string, viaPeerExchange bool) bool {
	key := addr
	if normalised, err := peer.NormalizePeerAddr(addr); err == nil {
		key = normalised
	}
	d.mu.Lock()
	if d.attempted[key] || d.ctx.Err() != nil || d.complete() {
		d.mu.Unlock()
		return false
	}
	if viaPeerExchange && len(d.attempted) >= d.opts.MaxPeers {
		d.mu.Unlock()
		return false
	}
	d.attempted[key] = true
	d.activePeers++
	d.mu.Unlock()
	if viaPeerExchange {
		d.node.recordPeerExchangeDialed()
	}
	go func() {
		_ = d.runPeer(d.ctx, addr)
		d.mu.Lock()
		d.activePeers--
		last := d.activePeers == 0
		d.mu.Unlock()
		if last {
			d.peersDoneOnce.Do(func() { close(d.peersDone) })
		}
	}()
	return true
}

// runPeer is one dialled peer's loop: handshake, then react to
// messages — track availability, store pieces, serve requests, and
// keep the request pipeline full of rarest-first picks.
func (d *download) runPeer(ctx context.Context, addr string) error {
	n := d.node
	// Blocklisted peers are refused before dialling (IP literal)
	// or before the handshake (hostname resolving into a blocked
	// network) — however the address was learned: explicit,
	// tracker, DHT or peer exchange makes no difference.
	if n.blocked.refuseOutboundHostPort(addr) {
		return ErrPeerBlocked
	}
	// A banned address is refused the same way, however it was
	// learned: being re-gossiped does not launder a corrupt
	// sender back into the download.
	if n.bans.refuseOutboundHostPort(addr, time.Now()) {
		return ErrPeerBanned
	}
	dialer := net.Dialer{Timeout: HandshakeTimeout}
	raw, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
	}
	if n.blocked.refuseOutboundAddr(raw.RemoteAddr()) {
		raw.Close()
		return ErrPeerBlocked
	}
	if n.bans.refuseOutboundAddr(raw.RemoteAddr(), time.Now()) {
		raw.Close()
		return ErrPeerBanned
	}
	c, err := peer.ExchangeHandshake(raw, n.root, n.id, HandshakeTimeout)
	if err != nil {
		return err
	}
	defer c.Close()
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()

	n.register(c)
	defer n.unregister(c)

	p := &dlPeer{
		conn:        c,
		session:     peer.NewSession(len(n.m.Pieces)),
		claimed:     make([]bool, len(n.m.Pieces)),
		mine:        make(map[int]bool),
		abandoned:   make(map[int]time.Time),
		wake:        make(chan struct{}, 1),
		blockPieces: make(map[int]bool),
		requested:   make(map[int]map[int]bool),
	}
	d.mu.Lock()
	d.peers[p] = struct{}{}
	d.mu.Unlock()
	defer d.releasePeer(p)

	if err := c.SendBitfield(n.st.Bitfield()); err != nil {
		return err
	}
	// Gossip our advertised address and known peers, and remember
	// this peer as known (passing it on to other connections).
	// The peer's own snapshot, arriving in reply, is how the
	// download discovers the rest of the swarm.
	n.sendPeerExchange(c, addr)
	n.learnPeers([]string{addr}, c)

	// Recv runs in its own goroutine so the loop can also react to
	// wake-ups from other peers freeing in-flight pieces. The read
	// deadline is refreshed per message received, so PeerTimeout
	// measures the peer's silence, not our wake-ups.
	type recvResult struct {
		msg *peer.Message
		err error
	}
	msgs := make(chan recvResult, 1)
	peerDone := make(chan struct{})
	defer close(peerDone)
	go func() {
		for {
			_ = c.SetReadDeadline(time.Now().Add(d.opts.PeerTimeout))
			msg, err := c.Recv()
			select {
			case msgs <- recvResult{msg, err}:
			case <-peerDone:
				return
			}
			if err != nil {
				return
			}
		}
	}()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.wake:
			// Pieces were freed elsewhere; fall through to refill.
		case r := <-msgs:
			if r.err != nil {
				return r.err
			}
			if err := d.handle(ctx, p, r.msg); err != nil {
				return err
			}
		}
		if d.complete() {
			d.signalDone()
			return nil
		}
		if err := d.updateInterest(p); err != nil {
			return err
		}
		if err := d.refill(p); err != nil {
			return err
		}
	}
}

// notifyOthers wakes every peer except `except` to refill its request
// pipeline. Non-blocking: a peer already awake needs no second nudge.
func (d *download) notifyOthers(except *dlPeer) {
	d.mu.Lock()
	targets := make([]*dlPeer, 0, len(d.peers))
	for p := range d.peers {
		if p != except {
			targets = append(targets, p)
		}
	}
	d.mu.Unlock()
	for _, p := range targets {
		select {
		case p.wake <- struct{}{}:
		default:
		}
	}
}

// handle folds one incoming message into the download. Returning an
// error drops the peer.
func (d *download) handle(ctx context.Context, p *dlPeer, msg *peer.Message) error {
	n := d.node
	switch msg.Type {
	case peer.MsgBitfield, peer.MsgHave:
		// Parse the claim before Apply so availability can be updated
		// for exactly the pieces newly claimed.
		var claimedNow []int
		if msg.Type == peer.MsgBitfield {
			bf, err := msg.Bitfield(len(n.m.Pieces))
			if err != nil {
				return err
			}
			for i := range p.claimed {
				if store.HasBit(bf, i) {
					claimedNow = append(claimedNow, i)
				}
			}
		} else {
			index, err := msg.Index()
			if err != nil {
				return err
			}
			claimedNow = []int{index}
		}
		if _, err := p.session.Apply(msg); err != nil {
			return err
		}
		d.mu.Lock()
		for _, i := range claimedNow {
			if i >= 0 && i < len(p.claimed) && !p.claimed[i] {
				p.claimed[i] = true
				d.picker.Observe(i)
			}
		}
		d.mu.Unlock()
		return nil

	case peer.MsgChoke:
		if _, err := p.session.Apply(msg); err != nil {
			return err
		}
		// A choke drops our pending requests on that peer; free the
		// pieces so other peers can be asked for them.
		d.mu.Lock()
		d.forgetPeerRequestsLocked(p)
		d.mu.Unlock()
		d.notifyOthers(p)
		return nil

	case peer.MsgUnchoke, peer.MsgInterested, peer.MsgNotInterested:
		if _, err := p.session.Apply(msg); err != nil {
			return err
		}
		if msg.Type == peer.MsgInterested || msg.Type == peer.MsgNotInterested {
			n.setInterested(p.conn, p.session.RemoteInterested)
		}
		return nil

	case peer.MsgPiece:
		index, data, err := msg.PieceData()
		if err != nil {
			return err
		}
		had := n.st.Has(index)
		// Verify before pacing, as in acceptPiece: corrupt
		// bytes earn a ban, not download budget. A duplicate
		// copy is verified too — a corrupt duplicate is the
		// same proof as a corrupt first copy — but skips the
		// wait, since it changes nothing and must not delay
		// completion. The wait paces storing/announcing and,
		// through the pipeline refill that follows, asking
		// for more.
		if !n.m.VerifyPiece(index, data) {
			return n.rejectCorruptPiece(p.conn, index)
		}
		if !had {
			if err := n.waitDownload(ctx, len(data)); err != nil {
				return err
			}
		}
		if err := n.st.Put(index, data); err != nil {
			// The piece verified, so this is our store failing,
			// not the sender's fault: drop the connection (the
			// download cannot proceed on it) but never ban.
			return fmt.Errorf("store piece %d from %s: %w", index, p.conn.RemoteAddr(), err)
		}
		n.recordDownload(p.conn, len(data))
		losers := d.settlePiece(index, p)
		for _, q := range losers {
			// First copy won; withdraw the duplicate requests.
			// A failed cancel only means that peer is already
			// going away — its copy, if it still arrives, is
			// discarded as a duplicate.
			if err := q.conn.SendCancel(index); err == nil {
				n.recordCancelSent()
			}
		}
		if !had {
			n.broadcastHave(index, p.conn)
			n.notifyAcquired()
			d.reportProgress(index)
		}
		return nil

	case peer.MsgBlock:
		return d.handleBlock(ctx, p, msg)

	case peer.MsgPeerExchange:
		p.pexSeen++
		if p.pexSeen > maxPeerExchangePerConn {
			return fmt.Errorf("peer %s exceeded %d peer-exchange messages", p.conn.RemoteAddr(), maxPeerExchangePerConn)
		}
		fresh, err := n.handlePeerExchange(msg, p.conn)
		if err != nil {
			return err
		}
		// Dial what we just learned: this is the swarm growing
		// past its starting peers. spawnPeer de-duplicates,
		// enforces MaxPeers, and refuses once the download is
		// complete or cancelled, so gossip can never resurrect a
		// finished download or dial unboundedly.
		for _, addr := range fresh {
			d.spawnPeer(addr, true)
		}
		return nil

	case peer.MsgRequest:
		index, err := msg.Index()
		if err != nil {
			return err
		}
		return n.servePiece(ctx, p.conn, index)

	case peer.MsgBlockRequest:
		r, err := msg.BlockRange()
		if err != nil {
			return err
		}
		return n.serveBlock(ctx, p.conn, r)

	case peer.MsgCancel:
		_, err := msg.Index()
		return err

	case peer.MsgBlockCancel:
		_, err := msg.BlockRange()
		return err

	default:
		return fmt.Errorf("unexpected %s message", msg.Type)
	}
}

// updateInterest announces interested / not-interested whenever the
// answer changes: we are interested exactly while this peer claims a
// piece we still miss.
func (d *download) updateInterest(p *dlPeer) error {
	if !p.session.UpdateInterest(d.missing()) {
		return nil
	}
	if p.session.AmInterested {
		return p.conn.SendInterested()
	}
	return p.conn.SendNotInterested()
}

// refill tops up this peer's request pipeline with rarest-first picks
// from the pieces it claims, skipping pieces already in flight from
// any peer. It does nothing while the peer is choking us.
func (d *download) refill(p *dlPeer) error {
	n := d.node
	if p.session.RemoteChoking {
		return nil
	}
	missing := d.missing()
	candidates := p.session.Candidates(missing)
	useBlocks := d.useBlocks(p)
	if !useBlocks {
		// A whole-piece message must fit the wire payload cap; a
		// larger piece can only come from a block-capable peer (or
		// a web seed), so never claim it here and stall on a
		// request the peer cannot answer.
		fit := candidates[:0]
		for _, i := range candidates {
			if n.m.Pieces[i].Length <= peer.MaxPayloadSize-4 {
				fit = append(fit, i)
			}
		}
		candidates = fit
	}
	enteredEndgame := false
	for {
		d.mu.Lock()
		if len(p.mine) >= d.opts.MaxInFlightPerPeer {
			d.mu.Unlock()
			break
		}
		// Endgame: every missing piece is already in flight
		// somewhere, so an idle pipeline can only help by
		// duplicating a request. Outside endgame a piece is
		// requested from one peer at a time. Either way this
		// peer never duplicates its own outstanding request.
		endgame := !d.opts.NoEndgame && d.allInFlightLocked(missing)
		exclude := make(map[int]bool, len(p.mine)+len(d.inflight)+len(d.webClaims))
		for i := range p.mine {
			exclude[i] = true
		}
		if !endgame {
			for i := range d.inflight {
				exclude[i] = true
			}
			// A web-seed worker is already fetching these; asking a
			// peer too would duplicate the traffic. Endgame may
			// still duplicate, first copy wins.
			for i := range d.webClaims {
				exclude[i] = true
			}
		}
		index, ok := d.picker.Pick(candidates, exclude)
		if !ok {
			d.mu.Unlock()
			break
		}
		duplicate := len(d.inflight[index]) > 0
		d.claimLocked(p, index, time.Now())
		if useBlocks {
			// Claim the piece for range fetching; the partial
			// (created now, or kept from an earlier peer) decides
			// which blocks are still needed.
			d.partialLocked(index)
			if p.blockPieces == nil {
				p.blockPieces = make(map[int]bool)
			}
			p.blockPieces[index] = true
		}
		if duplicate {
			n.recordEndgameDuplicate()
		}
		if !d.opts.NoEndgame && d.allInFlightLocked(missing) {
			enteredEndgame = true
		}
		d.mu.Unlock()

		var sendErr error
		if useBlocks {
			sendErr = d.topUpBlocks(p)
		} else {
			sendErr = p.conn.SendRequest(index)
		}
		if sendErr != nil {
			d.mu.Lock()
			d.unclaimLocked(p, index)
			d.mu.Unlock()
			return sendErr
		}
	}
	if enteredEndgame {
		// The tail is now fully in flight; idle peers should
		// start duplicating instead of waiting to be woken by
		// an arrival that may be the slow one.
		d.notifyOthers(p)
	}
	return nil
}

// allInFlightLocked reports whether every missing piece has at
// least one active request outstanding — the endgame condition.
// Caller holds d.mu.
func (d *download) allInFlightLocked(missing []int) bool {
	if len(missing) == 0 {
		return false
	}
	for _, i := range missing {
		if len(d.inflight[i]) == 0 {
			return false
		}
	}
	return true
}

// claimLocked records an active request for index from p sent at
// now. Caller holds d.mu.
func (d *download) claimLocked(p *dlPeer, index int, now time.Time) {
	holders := d.inflight[index]
	if holders == nil {
		holders = make(map[*dlPeer]time.Time)
		d.inflight[index] = holders
	}
	holders[p] = now
	p.mine[index] = true
	delete(p.abandoned, index)
}

// unclaimLocked drops p's active request for index, if any, and
// frees its pipeline slot. Caller holds d.mu.
func (d *download) unclaimLocked(p *dlPeer, index int) {
	if holders := d.inflight[index]; holders != nil {
		delete(holders, p)
		if len(holders) == 0 {
			delete(d.inflight, index)
		}
	}
	delete(p.mine, index)
	delete(p.abandoned, index)
	d.clearBlockRequestsLocked(p, index)
}

// forgetPeerRequestsLocked drops every outstanding request to p —
// the peer choked us or is leaving, so its pieces return to the
// pool. Caller holds d.mu.
func (d *download) forgetPeerRequestsLocked(p *dlPeer) {
	defer d.signalChangedLocked()
	for i := range p.mine {
		if holders := d.inflight[i]; holders != nil {
			delete(holders, p)
			if len(holders) == 0 {
				delete(d.inflight, i)
			}
		}
		d.clearBlockRequestsLocked(p, i)
	}
	clear(p.mine)
	clear(p.abandoned)
	// Partial assemblies are deliberately kept: blocks this peer
	// already sent stay folded in, and the next peer is asked only
	// for the blocks still missing.
}

// settlePiece records that piece index has arrived from winner and
// returns the other peers still holding an outstanding request for
// it, whose requests the caller should cancel. A duplicate arrival
// (the piece was already settled) returns no losers.
func (d *download) settlePiece(index int, winner *dlPeer) []*dlPeer {
	d.mu.Lock()
	defer d.mu.Unlock()
	defer d.signalChangedLocked()
	var losers []*dlPeer
	for q := range d.peers {
		if q != winner && q.mine[index] {
			losers = append(losers, q)
		}
		delete(q.mine, index)
		delete(q.abandoned, index)
		d.clearBlockRequestsLocked(q, index)
	}
	delete(d.inflight, index)
	delete(d.partials, index)
	return losers
}

// expireRequests is one reaper pass at time now. An active request
// older than RequestTimeout is abandoned: the piece leaves the
// in-flight set so another peer can fetch it, but the request to
// the slow peer is left outstanding (it may still deliver, and
// re-asking it would only restart its work) and keeps occupying
// that peer's pipeline slot. An abandoned request that stays
// undelivered for a second RequestTimeout with nobody else actively
// fetching the piece is cancelled outright and the piece returns to
// the pool for a fresh request — that covers a peer that silently
// ignores requests while staying connected. Outstanding requests
// for pieces that arrived by another route (an inbound connection)
// are likewise cancelled and cleared. Peers are woken whenever
// anything was freed, so freed pieces are re-requested at once
// rather than on the next message.
func (d *download) expireRequests(now time.Time) {
	type cancelReq struct {
		p     *dlPeer
		index int
	}
	var cancels []cancelReq
	timedOut := 0

	d.mu.Lock()
	for index, holders := range d.inflight {
		for p, sent := range holders {
			if now.Sub(sent) >= d.opts.RequestTimeout {
				delete(holders, p)
				p.abandoned[index] = now
				timedOut++
			}
		}
		if len(holders) == 0 {
			delete(d.inflight, index)
		}
	}
	for p := range d.peers {
		for index := range p.mine {
			_, active := d.inflight[index][p]
			switch {
			case d.node.st.Has(index):
				// Arrived via another route; withdraw.
				d.unclaimLocked(p, index)
				delete(d.partials, index)
				cancels = append(cancels, cancelReq{p, index})
			case !active && len(d.inflight[index]) == 0 &&
				now.Sub(p.abandoned[index]) >= d.opts.RequestTimeout:
				d.unclaimLocked(p, index)
				cancels = append(cancels, cancelReq{p, index})
			}
		}
	}
	d.mu.Unlock()

	if timedOut == 0 && len(cancels) == 0 {
		return
	}
	d.mu.Lock()
	d.signalChangedLocked()
	d.mu.Unlock()
	for i := 0; i < timedOut; i++ {
		d.node.recordRequestTimeout()
	}
	for _, c := range cancels {
		if err := c.p.conn.SendCancel(c.index); err == nil {
			d.node.recordCancelSent()
		}
	}
	d.notifyOthers(nil)
}

// releasePeer returns a departing peer's in-flight pieces to the pool
// and forgets its availability claims, so its pieces become rarer —
// and therefore higher priority — for the peers that remain.
func (d *download) releasePeer(p *dlPeer) {
	d.mu.Lock()
	delete(d.peers, p)
	d.forgetPeerRequestsLocked(p)
	for i, claimed := range p.claimed {
		if claimed {
			d.picker.Forget(i)
		}
	}
	d.mu.Unlock()
	// Freed pieces may be exactly what an idle peer was waiting for.
	d.notifyOthers(p)
}
