package swarm

import (
	"context"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/peer"
	"github.com/Karnchoudhary-99/p2p-share/internal/store"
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
	// OnProgress, if set, is called after each newly stored piece
	// with the held and total piece counts. It is called from peer
	// goroutines and must be safe for concurrent use.
	OnProgress func(have, total int)
}

func (o DownloadOptions) withDefaults() DownloadOptions {
	if o.MaxInFlightPerPeer <= 0 {
		o.MaxInFlightPerPeer = 4
	}
	if o.PeerTimeout <= 0 {
		o.PeerTimeout = 2 * time.Minute
	}
	return o
}

// download is the shared state of one Download call: piece
// availability across all dialled peers and which peer each in-flight
// request belongs to. Guarded by mu; peer goroutines hold it only for
// bookkeeping, never across network I/O.
type download struct {
	node *Node
	opts DownloadOptions

	mu       sync.Mutex
	picker   *Picker
	inflight map[int]*dlPeer
	peers    map[*dlPeer]struct{}
	done     chan struct{}
	doneOnce sync.Once
}

// dlPeer is one dialled connection's download state, owned by its
// goroutine except for mine/inflight bookkeeping under download.mu.
type dlPeer struct {
	conn    *peer.Conn
	session *peer.Session
	claimed []bool // pieces this peer says it holds (for availability)
	mine    map[int]bool
	// wake nudges the peer's loop to refill its request pipeline when
	// pieces are freed elsewhere (another peer choked, dropped, or
	// disconnected). Without it, a peer that went idle because every
	// missing piece was in flight from a now-gone peer would sleep
	// until its silence timeout — a download-wide stall.
	wake chan struct{}
}

func (d *download) signalDone() { d.doneOnce.Do(func() { close(d.done) }) }

// Download fetches every missing piece from the peers at addrs
// (host:port), in parallel, rarest-first, until the store is
// complete. Pieces already held are kept (resume), verified pieces
// are announced to the other peers as they land, and requests from
// dialled peers for pieces we hold are served along the way — a
// leecher uploads what it has, like any swarm member.
//
// A piece is requested from at most one peer at a time. A peer that
// disconnects, stalls past PeerTimeout, or sends a corrupt piece is
// dropped and its in-flight pieces return to the pool for the
// remaining peers. Download returns an error if every peer is gone
// before completion, or ctx.Err() if ctx is cancelled. Pieces stored
// before a failure stay stored, so calling Download again resumes.
//
// One Download at a time per Node; Serve may run alongside it.
func (n *Node) Download(ctx context.Context, addrs []string, opts DownloadOptions) error {
	if n.st.Complete() {
		return nil
	}
	if len(addrs) == 0 {
		return fmt.Errorf("no peers given and %d of %d pieces are missing",
			len(n.st.Missing()), len(n.m.Pieces))
	}
	opts = opts.withDefaults()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// Dialled peers can request pieces from us too; the choker
	// decides which of them we serve while downloading.
	release := n.acquireChokeLoop()
	defer release()

	d := &download{
		node:     n,
		opts:     opts,
		picker:   NewPicker(len(n.m.Pieces)),
		inflight: make(map[int]*dlPeer),
		peers:    make(map[*dlPeer]struct{}),
		done:     make(chan struct{}),
	}

	// The store can also be completed by inbound connections (Serve
	// running alongside); watch for that so Download does not wait
	// on its own peers for pieces that already arrived.
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-n.acquired:
				if n.st.Complete() {
					d.signalDone()
					return
				}
			}
		}
	}()

	var wg sync.WaitGroup
	for _, addr := range addrs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = d.runPeer(ctx, addr)
		}()
	}
	peersGone := make(chan struct{})
	go func() { wg.Wait(); close(peersGone) }()

	select {
	case <-d.done:
		cancel()
		<-peersGone
		return nil
	case <-peersGone:
		if n.st.Complete() {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("all peers disconnected with %d of %d pieces still missing",
			len(n.st.Missing()), len(n.m.Pieces))
	case <-ctx.Done():
		cancel()
		<-peersGone
		return ctx.Err()
	}
}

// runPeer is one dialled peer's loop: handshake, then react to
// messages — track availability, store pieces, serve requests, and
// keep the request pipeline full of rarest-first picks.
func (d *download) runPeer(ctx context.Context, addr string) error {
	n := d.node
	dialer := net.Dialer{Timeout: HandshakeTimeout}
	raw, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return err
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
		conn:    c,
		session: peer.NewSession(len(n.m.Pieces)),
		claimed: make([]bool, len(n.m.Pieces)),
		mine:    make(map[int]bool),
		wake:    make(chan struct{}, 1),
	}
	d.mu.Lock()
	d.peers[p] = struct{}{}
	d.mu.Unlock()
	defer d.releasePeer(p)

	if err := c.SendBitfield(n.st.Bitfield()); err != nil {
		return err
	}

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
			if err := d.handle(p, r.msg); err != nil {
				return err
			}
		}
		if n.st.Complete() {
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
func (d *download) handle(p *dlPeer, msg *peer.Message) error {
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
		for i := range p.mine {
			if d.inflight[i] == p {
				delete(d.inflight, i)
			}
		}
		clear(p.mine)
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
		if err := n.st.Put(index, data); err != nil {
			// Corrupt or out-of-manifest piece: never stored, and
			// the sender is dropped — it does not hold what it
			// claims, or is not speaking for this manifest.
			return fmt.Errorf("reject piece %d from %s: %w", index, p.conn.RemoteAddr(), err)
		}
		n.recordDownload(p.conn, len(data))
		d.mu.Lock()
		delete(d.inflight, index)
		delete(p.mine, index)
		d.mu.Unlock()
		if !had {
			n.broadcastHave(index, p.conn)
			n.notifyAcquired()
			if d.opts.OnProgress != nil {
				d.opts.OnProgress(n.st.Count(), len(n.m.Pieces))
			}
		}
		return nil

	case peer.MsgRequest:
		index, err := msg.Index()
		if err != nil {
			return err
		}
		return n.servePiece(p.conn, index)

	case peer.MsgCancel:
		_, err := msg.Index()
		return err

	default:
		return fmt.Errorf("unexpected %s message", msg.Type)
	}
}

// updateInterest announces interested / not-interested whenever the
// answer changes: we are interested exactly while this peer claims a
// piece we still miss.
func (d *download) updateInterest(p *dlPeer) error {
	if !p.session.UpdateInterest(d.node.st.Missing()) {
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
	candidates := p.session.Candidates(n.st.Missing())
	for {
		d.mu.Lock()
		if len(p.mine) >= d.opts.MaxInFlightPerPeer {
			d.mu.Unlock()
			return nil
		}
		exclude := make(map[int]bool, len(d.inflight))
		for i := range d.inflight {
			exclude[i] = true
		}
		index, ok := d.picker.Pick(candidates, exclude)
		if !ok {
			d.mu.Unlock()
			return nil
		}
		d.inflight[index] = p
		p.mine[index] = true
		d.mu.Unlock()

		if err := p.conn.SendRequest(index); err != nil {
			d.mu.Lock()
			if d.inflight[index] == p {
				delete(d.inflight, index)
			}
			delete(p.mine, index)
			d.mu.Unlock()
			return err
		}
	}
}

// releasePeer returns a departing peer's in-flight pieces to the pool
// and forgets its availability claims, so its pieces become rarer —
// and therefore higher priority — for the peers that remain.
func (d *download) releasePeer(p *dlPeer) {
	d.mu.Lock()
	delete(d.peers, p)
	for i := range p.mine {
		if d.inflight[i] == p {
			delete(d.inflight, i)
		}
	}
	clear(p.mine)
	for i, claimed := range p.claimed {
		if claimed {
			d.picker.Forget(i)
		}
	}
	d.mu.Unlock()
	// Freed pieces may be exactly what an idle peer was waiting for.
	d.notifyOthers(p)
}
