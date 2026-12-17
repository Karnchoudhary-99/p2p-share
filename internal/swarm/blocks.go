package swarm

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/peer"
)

// partialPiece assembles one piece from blocks. It lives on the
// download, not on a peer connection: when the peer that sent some
// blocks chokes, disconnects or times out, the blocks already here
// stay, and the next peer is asked only for the ones still missing.
// That is the whole point of block requests — whole-piece requests
// throw away all progress inside a piece when a peer leaves.
//
// A partial is only ever created for a piece some peer has claimed
// (an in-flight request), so the number of partials — and therefore
// assembly memory — is bounded by the request pipeline, not by the
// file size. A peer cannot force allocations for pieces nobody
// asked it for: unsolicited blocks are ignored.
type partialPiece struct {
	index     int
	buf       []byte
	blockSize int
	have      []bool // per block
	received  int    // blocks present
	// contributors sent at least one accepted block. If the
	// assembled piece fails its hash and there is exactly one
	// contributor, that peer is provably corrupt and is dropped,
	// like a corrupt whole piece. With several contributors the
	// bad block cannot be attributed, so the partial is discarded
	// and the piece re-fetched without punishing anyone.
	contributors map[*dlPeer]bool
	// resumed marks blocks loaded from disk at download start
	// (partial-piece persistence). Their sender is unknown, so a
	// hash failure can never be attributed to a peer of this run
	// alone — soleContributor reports nil for a resumed partial.
	resumed bool
}

func newPartialPiece(index, pieceLen, blockSize int) *partialPiece {
	n := (pieceLen + blockSize - 1) / blockSize
	return &partialPiece{
		index:        index,
		buf:          make([]byte, pieceLen),
		blockSize:    blockSize,
		have:         make([]bool, n),
		contributors: make(map[*dlPeer]bool),
	}
}

// blockRange is the (begin, length) of block i; the last block of a
// piece may be short.
func (p *partialPiece) blockRange(i int) (begin, length int) {
	begin = i * p.blockSize
	length = p.blockSize
	if begin+length > len(p.buf) {
		length = len(p.buf) - begin
	}
	return begin, length
}

// missing lists the block requests still needed to complete the
// piece, in order.
func (p *partialPiece) missing() []peer.BlockRequest {
	var out []peer.BlockRequest
	for i, held := range p.have {
		if held {
			continue
		}
		begin, length := p.blockRange(i)
		out = append(out, peer.BlockRequest{Index: p.index, Begin: begin, Length: length})
	}
	return out
}

func (p *partialPiece) complete() bool { return p.received == len(p.have) }

// add folds one received block into the assembly. It reports whether
// the block was new (a duplicate changes nothing and must not be
// charged download budget twice) and whether the piece is now
// complete. A block that does not line up with the block grid —
// unaligned begin, wrong length for its offset, past the end of the
// piece — is a protocol violation by the sender, reported as an
// error so the caller can drop it: an honest peer only ever sends
// exactly what was requested.
// validate checks a block against the grid without folding it in,
// so a caller can reject an off-grid block before spending download
// budget on it.
func (p *partialPiece) validate(begin, length int) error {
	if begin < 0 || begin >= len(p.buf) || begin%p.blockSize != 0 {
		return fmt.Errorf(
			"block begin %d does not line up with %d-byte blocks of piece %d (%d bytes)",
			begin, p.blockSize, p.index, len(p.buf))
	}
	_, want := p.blockRange(begin / p.blockSize)
	if length != want {
		return fmt.Errorf(
			"block at %d of piece %d is %d bytes, want %d",
			begin, p.index, length, want)
	}
	return nil
}

func (p *partialPiece) add(begin int, data []byte, from *dlPeer) (added, complete bool, err error) {
	if err := p.validate(begin, len(data)); err != nil {
		return false, false, err
	}
	i := begin / p.blockSize
	if p.have[i] {
		return false, p.complete(), nil
	}
	copy(p.buf[begin:], data)
	p.have[i] = true
	p.received++
	if from != nil {
		p.contributors[from] = true
	}
	return true, p.complete(), nil
}

// soleContributor is the only peer that sent accepted blocks, or nil
// when zero or several did — or when some blocks were resumed from
// disk, since the bad block might be one of those.
func (p *partialPiece) soleContributor() *dlPeer {
	if p.resumed || len(p.contributors) != 1 {
		return nil
	}
	for q := range p.contributors {
		return q
	}
	return nil
}

// blockRequestsFor lists every block of a piece, for a fresh request
// with no partial progress.
func blockRequestsFor(index, pieceLen, blockSize int) []peer.BlockRequest {
	return newPartialPiece(index, pieceLen, blockSize).missing()
}

// normaliseBlockSize clamps a configured block size to the protocol
// bounds; zero means the default.
func normaliseBlockSize(n int) int {
	if n <= 0 {
		return peer.DefaultBlockSize
	}
	if n < peer.MinBlockSize {
		return peer.MinBlockSize
	}
	if n > peer.MaxBlockLength {
		return peer.MaxBlockLength
	}
	return n
}

// useBlocks reports whether pieces claimed from p are fetched by
// range: the peer advertised the capability and blocks are not
// disabled. Every other peer is asked whole, exactly as before
// blocks existed.
func (d *download) useBlocks(p *dlPeer) bool {
	return !d.opts.NoBlocks && p.conn.RemoteSupportsBlocks
}

// partialLocked returns the partial assembly for index, creating it
// on first claim. Caller holds d.mu.
func (d *download) partialLocked(index int) *partialPiece {
	if d.partials == nil {
		d.partials = make(map[int]*partialPiece)
	}
	part := d.partials[index]
	if part == nil {
		part = newPartialPiece(index, int(d.node.m.Pieces[index].Length),
			normaliseBlockSize(d.opts.BlockSize))
		d.partials[index] = part
	}
	return part
}

// preloadPartials seeds the partial assemblies from blocks an
// earlier run persisted, before any peer is dialled, so the first
// claim on a half-fetched piece asks only for its missing blocks.
// Only wanted, not-yet-held pieces are loaded; a partial for an
// unwanted piece stays on disk for a later, wider download. The
// blocks are unverified — the assembled piece still has to pass
// its hash, and a failure discards the partial without blaming
// anyone (see partialPiece.resumed). Load errors are ignored: a
// partial that cannot be read is simply re-fetched.
func (d *download) preloadPartials() {
	if d.opts.NoBlocks || d.opts.NoPartialResume {
		return
	}
	resumed := 0
	for _, index := range d.wanted {
		if d.node.st.Has(index) {
			continue
		}
		saved, ok, err := d.node.st.LoadPartial(index, d.opts.BlockSize)
		if err != nil || !ok {
			continue
		}
		part := newPartialPiece(index, int(d.node.m.Pieces[index].Length),
			d.opts.BlockSize)
		copy(part.buf, saved.Data)
		copy(part.have, saved.Have)
		part.received = saved.Received()
		part.resumed = true
		d.partials[index] = part
		resumed += part.received
	}
	if resumed > 0 {
		d.node.recordBlocksResumed(int64(resumed))
	}
}

// persistBlock appends one newly accepted block to the piece's
// partial file in the store, so an interrupted download resumes
// mid-piece. The append is one write of the block itself, however
// large the piece. persistMu serialises appends against the
// corrupt-assembly cleanup, so a block of a failed assembly cannot
// be written back after its partial file was deleted. A failure is
// counted, never fatal: persistence is an optimisation, and a full
// or read-only disk must not kill a download that is otherwise
// progressing.
func (d *download) persistBlock(index, begin int, data []byte) {
	if d.opts.NoPartialResume {
		return
	}
	d.persistMu.Lock()
	defer d.persistMu.Unlock()
	d.mu.Lock()
	part := d.partials[index]
	live := part != nil && !part.complete()
	blockSize := d.opts.BlockSize
	if live {
		blockSize = part.blockSize
	}
	d.mu.Unlock()
	if !live {
		return // settled or discarded while this block was in flight
	}
	if err := d.node.st.AppendPartialBlock(index, blockSize, begin, data); err != nil {
		d.node.recordPartialSaveFailure()
	}
}

// clearBlockRequestsLocked forgets p's outstanding block requests
// for index (the piece settled, was freed, or the peer is leaving).
// The partial assembly itself is kept unless the caller deletes it:
// blocks already received stay useful. Caller holds d.mu.
func (d *download) clearBlockRequestsLocked(p *dlPeer, index int) {
	p.outstandingBlocks -= len(p.requested[index])
	delete(p.requested, index)
	delete(p.blockPieces, index)
}

// topUpBlocks fills p's block-request window with the next missing
// blocks of the pieces it has claimed in block mode, skipping blocks
// already outstanding to it and pieces whose request timed out (a
// slow peer is not fed fresh blocks; its outstanding ones may still
// land and are folded in). It runs only on p's own goroutine.
func (d *download) topUpBlocks(p *dlPeer) error {
	for {
		d.mu.Lock()
		if p.outstandingBlocks >= maxOutstandingBlocksPerPeer {
			d.mu.Unlock()
			return nil
		}
		indexes := make([]int, 0, len(p.blockPieces))
		for index := range p.blockPieces {
			indexes = append(indexes, index)
		}
		sort.Ints(indexes)
		var next *peer.BlockRequest
		for _, index := range indexes {
			if _, slow := p.abandoned[index]; slow {
				continue
			}
			part := d.partials[index]
			if part == nil {
				continue
			}
			for _, r := range part.missing() {
				if !p.requested[index][r.Begin] {
					req := r
					next = &req
					break
				}
			}
			if next != nil {
				break
			}
		}
		if next == nil {
			d.mu.Unlock()
			return nil
		}
		if p.requested == nil {
			p.requested = make(map[int]map[int]bool)
		}
		if p.requested[next.Index] == nil {
			p.requested[next.Index] = make(map[int]bool)
		}
		p.requested[next.Index][next.Begin] = true
		p.outstandingBlocks++
		d.mu.Unlock()

		if err := p.conn.SendBlockRequest(*next); err != nil {
			d.mu.Lock()
			delete(p.requested[next.Index], next.Begin)
			p.outstandingBlocks--
			d.mu.Unlock()
			return err
		}
	}
}

// handleBlock folds one received block into its piece's partial
// assembly. Returning an error drops the peer: an off-grid block, or
// a completed assembly that fails its hash when this peer sent every
// block of it. Blocks nobody asked this peer for are ignored, not
// punished — endgame losers and late arrivals after a cancel are
// normal — and ignoring them is also what bounds assembly memory to
// pieces actually claimed.
func (d *download) handleBlock(ctx context.Context, p *dlPeer, msg *peer.Message) error {
	n := d.node
	index, begin, data, err := msg.BlockData()
	if err != nil {
		return err
	}
	if index < 0 || index >= len(n.m.Pieces) {
		return fmt.Errorf("reject block for piece %d from %s: out of range",
			index, p.conn.RemoteAddr())
	}
	if n.st.Has(index) {
		return nil // already landed whole or from another peer
	}

	d.mu.Lock()
	part := d.partials[index]
	if part == nil || !p.blockPieces[index] {
		d.mu.Unlock()
		return nil // unsolicited: no assembly to fold it into
	}
	if err := part.validate(begin, len(data)); err != nil {
		d.mu.Unlock()
		return fmt.Errorf("reject block from %s: %w", p.conn.RemoteAddr(), err)
	}
	duplicate := part.have[begin/part.blockSize]
	d.mu.Unlock()
	if duplicate {
		// Already folded in (endgame duplicate or a re-send). It
		// changes nothing and must not spend download budget.
		d.noteBlockArrival(p, index, begin)
		return d.topUpBlocks(p)
	}
	// Pace before folding in, as whole pieces are paced before
	// storing: the wait throttles the pipeline refill that asks
	// for more. A block cannot be hash-checked alone, so unlike a
	// whole piece there is no verify-before-pacing step; the
	// assembled piece is verified at completion.
	if err := n.waitDownload(ctx, len(data)); err != nil {
		return err
	}

	d.mu.Lock()
	part = d.partials[index]
	if part == nil || !p.blockPieces[index] {
		// Settled or freed while pacing; the block is moot.
		d.mu.Unlock()
		return nil
	}
	added, complete, err := part.add(begin, data, p)
	if err != nil {
		d.mu.Unlock()
		return fmt.Errorf("reject block from %s: %w", p.conn.RemoteAddr(), err)
	}
	var assembled []byte
	var sole *dlPeer
	if complete {
		assembled = part.buf
		sole = part.soleContributor()
	}
	d.mu.Unlock()

	d.noteBlockArrival(p, index, begin)
	if !added {
		return d.topUpBlocks(p)
	}
	n.recordDownload(p.conn, len(data))
	n.recordBlockReceived()
	if !complete {
		// Persist before asking for more: if the process dies
		// now, the next run resumes from this block instead of
		// re-fetching it.
		d.persistBlock(index, begin, data)
		return d.topUpBlocks(p)
	}

	// The piece is assembled; from here it is judged exactly like a
	// whole piece arrival.
	if !n.m.VerifyPiece(index, assembled) {
		d.freeCorruptPiece(index)
		// A sole contributor is provably the corrupt sender,
		// even when another peer delivered the final block of a
		// different assembly path — ban it, and close its
		// connection if it is not the one being handled here.
		banned := sole != nil && n.banCorruptPeer(sole.conn)
		if sole != nil && sole != p {
			sole.conn.Close()
		}
		d.notifyOthers(p)
		if sole == p {
			if banned {
				return fmt.Errorf("reject piece %d from %s: assembled from its blocks, hash mismatch (peer banned)",
					index, p.conn.RemoteAddr())
			}
			return fmt.Errorf("reject piece %d from %s: assembled from its blocks, hash mismatch",
				index, p.conn.RemoteAddr())
		}
		// Several contributors (or resumed blocks): the bad
		// block cannot be attributed, so nobody is punished;
		// the piece is simply re-fetched.
		return d.topUpBlocks(p)
	}
	had := n.st.Has(index)
	if err := n.st.Put(index, assembled); err != nil {
		// Verified above, so this is our store failing, not the
		// sender's fault: never ban for it.
		return fmt.Errorf("store piece %d from %s: %w", index, p.conn.RemoteAddr(), err)
	}
	losers := d.settlePiece(index, p)
	for _, q := range losers {
		// A whole-piece cancel withdraws block requests too.
		if err := q.conn.SendCancel(index); err == nil {
			n.recordCancelSent()
		}
	}
	if !had {
		n.broadcastHave(index, p.conn)
		n.notifyAcquired()
		if d.opts.OnProgress != nil && d.wantedSet[index] {
			d.opts.OnProgress(d.have(), len(d.wanted))
		}
	}
	// Freed pipeline slots and a freed block window: let idle peers
	// refill, and top up this peer's next pieces.
	d.notifyOthers(p)
	return d.topUpBlocks(p)
}

// noteBlockArrival clears the block from p's outstanding set and
// refreshes the piece request's clock: a peer that is delivering
// blocks is making progress, so neither the abandonment timeout nor
// the cancel timeout may fire on it while blocks keep arriving —
// a large piece legitimately takes longer than one RequestTimeout.
func (d *download) noteBlockArrival(p *dlPeer, index, begin int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if p.requested[index][begin] {
		delete(p.requested[index], begin)
		p.outstandingBlocks--
	}
	now := time.Now()
	if holders := d.inflight[index]; holders != nil {
		if _, ok := holders[p]; ok {
			holders[p] = now
		}
	}
	if _, ok := p.abandoned[index]; ok {
		p.abandoned[index] = now
	}
}

// freeCorruptPiece discards a failed assembly and every claim on the
// piece, so it returns to the pool for a fresh fetch. The persisted
// partial goes too: its blocks are part of the failed assembly and
// must not be resumed into the re-fetch.
func (d *download) freeCorruptPiece(index int) {
	// persistMu first (the same order persistBlock takes them):
	// no block of the failed assembly may be appended after the
	// partial file is deleted.
	d.persistMu.Lock()
	defer d.persistMu.Unlock()
	d.node.st.DeletePartial(index)
	d.mu.Lock()
	defer d.mu.Unlock()
	defer d.signalChangedLocked()
	delete(d.partials, index)
	delete(d.inflight, index)
	for q := range d.peers {
		delete(q.mine, index)
		delete(q.abandoned, index)
		d.clearBlockRequestsLocked(q, index)
	}
}
