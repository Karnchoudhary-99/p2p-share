package swarm

import (
	"context"

	"github.com/Karnchoudhary-99/p2p-share/internal/webseed"
)

// runWebSeedWorker is one web-seed fetch worker inside Download. It
// repeatedly claims a wanted piece that no peer is fetching and no
// other worker has claimed — rarest-first, like peer requests, so
// web seeds strengthen exactly the pieces the swarm is short of —
// and fetches it from the seeds in rotation. A piece every seed
// fails is marked webFailed and left to the peers; the worker moves
// on rather than retrying a broken seed forever. The worker exits
// when the download completes, ctx is cancelled, or no claimable
// piece remains and none can appear (every missing piece is
// webFailed; pieces merely in flight from peers keep it waiting,
// because a peer timeout or disconnect frees them for the seeds).
func (d *download) runWebSeedWorker(ctx context.Context, seeds []*webseed.Client, start int) {
	for {
		index, wait, ok := d.claimWebPiece()
		if !ok {
			if wait == nil {
				return // nothing left the seeds can do
			}
			select {
			case <-ctx.Done():
				return
			case <-d.done:
				return
			case <-wait:
				continue
			}
		}
		d.fetchWebPiece(ctx, seeds, start, index)
		if ctx.Err() != nil {
			return
		}
		if d.complete() {
			d.signalDone()
			return
		}
	}
}

// claimWebPiece picks and claims the next piece for a web-seed
// worker. ok=false with a non-nil wait channel means every missing
// piece is currently claimed elsewhere — wait for the claimable set
// to change. ok=false with wait=nil means the seeds are done: the
// download is complete, or every missing piece has failed on every
// seed.
func (d *download) claimWebPiece() (index int, wait chan struct{}, ok bool) {
	missing := d.missing()
	if len(missing) == 0 {
		return 0, nil, false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	// missing was computed before the lock; a piece stored since
	// (its claim already released) must not be claimed again, or
	// two workers fetch the same piece and the duplicate lands in
	// the stats.
	still := missing[:0]
	for _, i := range missing {
		if !d.node.st.Has(i) {
			still = append(still, i)
		}
	}
	missing = still
	if len(missing) == 0 {
		return 0, nil, false
	}
	exclude := make(map[int]bool, len(d.inflight)+len(d.webClaims)+len(d.webFailed))
	for i := range d.inflight {
		exclude[i] = true
	}
	for i := range d.webClaims {
		exclude[i] = true
	}
	for i := range d.webFailed {
		exclude[i] = true
	}
	index, ok = d.picker.Pick(missing, exclude)
	if ok {
		d.webClaims[index] = true
		return index, nil, true
	}
	// Nothing claimable right now. Waiting only helps if some
	// missing piece is in flight (peer or worker) rather than
	// webFailed: in-flight pieces can be freed, failed ones
	// cannot become fetchable again.
	for _, i := range missing {
		if !d.webFailed[i] {
			return 0, d.changed, false
		}
	}
	return 0, nil, false
}

// fetchWebPiece tries each seed in rotation for one claimed piece
// and stores the first verified copy. The claim is always released
// and waiting workers woken, whatever happens.
func (d *download) fetchWebPiece(ctx context.Context, seeds []*webseed.Client, start, index int) {
	n := d.node
	defer func() {
		d.mu.Lock()
		delete(d.webClaims, index)
		d.signalChangedLocked()
		d.mu.Unlock()
		// Freed claim (or a stored piece) may let an idle peer
		// refill its pipeline.
		d.notifyOthers(nil)
	}()

	// Pace before fetching: unlike a peer piece, which is already
	// here when we see it, a web-seed fetch is ours to schedule, so
	// the cap can hold the bytes off the wire entirely. One wait
	// per piece, not per seed attempt — the piece lands once.
	if err := n.waitDownload(ctx, int(n.m.Pieces[index].Length)); err != nil {
		return
	}
	var lastErr error
	for i := range seeds {
		seed := seeds[(start+i)%len(seeds)]
		data, err := seed.FetchPiece(ctx, index)
		if err != nil {
			if ctx.Err() != nil {
				// Cancelled because the download completed (or
				// the caller gave up): not a seed failure.
				return
			}
			lastErr = err
			n.recordWebSeedFailure()
			continue
		}
		had := n.st.Has(index)
		if err := n.st.Put(index, data); err != nil {
			// FetchPiece already hash-verified, so this is a store
			// failure, not a bad seed. Marking the piece failed
			// keeps workers from spinning on it; peers face the
			// same store and the download error will say so.
			lastErr = err
			break
		}
		n.recordWebSeedPiece(len(data), !had)
		// Withdraw peer requests for the piece we just landed,
		// exactly as when a peer wins the race.
		for _, q := range d.settlePiece(index, nil) {
			if err := q.conn.SendCancel(index); err == nil {
				n.recordCancelSent()
			}
		}
		if !had {
			n.broadcastHave(index, nil)
			n.notifyAcquired()
			if d.opts.OnProgress != nil && d.wantedSet[index] {
				d.opts.OnProgress(d.have(), len(d.wanted))
			}
		}
		return
	}
	_ = lastErr // per-seed errors are counted in Stats; the piece
	// itself is what matters, and it is left to the peers.
	d.mu.Lock()
	d.webFailed[index] = true
	d.mu.Unlock()
}
