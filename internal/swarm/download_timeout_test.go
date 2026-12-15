package swarm

import (
	"context"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
	"github.com/Karnchoudhary-99/p2p-share/internal/peer"
)

// scriptedPeer is a scripted swarm member speaking the real wire
// protocol: it handshakes, claims every piece, unchokes, then lets
// the test decide what a request gets — an instant piece, a delayed
// piece, or silence. Requests and cancels it receives are recorded
// on channels for assertions.
type scriptedPeer struct {
	addr     string
	requests chan int
	cancels  chan int
}

func startScriptedPeer(t *testing.T, m *manifest.Manifest, data []byte,
	announceDelay time.Duration,
	answer func(c *peer.Conn, index int, piece []byte)) *scriptedPeer {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	fp := &scriptedPeer{
		addr:     ln.Addr().String(),
		requests: make(chan int, 64),
		cancels:  make(chan int, 64),
	}
	root, err := peer.RootHashFromHex(m.RootHash)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		raw, err := ln.Accept()
		if err != nil {
			return
		}
		id, err := peer.NewPeerID()
		if err != nil {
			raw.Close()
			return
		}
		c, err := peer.ExchangeHandshake(raw, root, id, 5*time.Second)
		if err != nil {
			return
		}
		defer c.Close()
		if announceDelay > 0 {
			time.Sleep(announceDelay)
		}
		// Claim every piece; spare bits beyond the manifest must
		// stay zero or the leecher rightly rejects the bitfield.
		bf := make([]byte, (len(m.Pieces)+7)/8)
		for i := range m.Pieces {
			bf[i/8] |= 1 << (7 - i%8)
		}
		if err := c.SendBitfield(bf); err != nil {
			return
		}
		if err := c.SendUnchoke(); err != nil {
			return
		}
		for {
			msg, err := c.Recv()
			if err != nil {
				return
			}
			switch msg.Type {
			case peer.MsgRequest, peer.MsgBlockRequest:
				// Test pieces are smaller than one block, so a
				// block request is a request for the whole piece;
				// answering with the piece exercises the same
				// scheduling paths.
				var index int
				if msg.Type == peer.MsgRequest {
					index, err = msg.Index()
				} else {
					var r peer.BlockRequest
					r, err = msg.BlockRange()
					index = r.Index
				}
				if err != nil {
					return
				}
				fp.requests <- index
				if answer != nil {
					p := m.Pieces[index]
					answer(c, index, data[p.Offset:p.Offset+p.Length])
				}
			case peer.MsgCancel:
				index, err := msg.Index()
				if err != nil {
					return
				}
				fp.cancels <- index
			}
		}
	}()
	return fp
}

func answerInstantly(c *peer.Conn, index int, piece []byte) {
	_ = c.SendPiece(index, piece)
}

func answerAfter(delay time.Duration) func(*peer.Conn, int, []byte) {
	return func(c *peer.Conn, index int, piece []byte) {
		// Answer from a goroutine so the fake keeps reading —
		// in particular the cancel that should withdraw this
		// request when another peer wins the race.
		go func() {
			time.Sleep(delay)
			_ = c.SendPiece(index, piece)
		}()
	}
}

func downloadWith(t *testing.T, node *Node, opts DownloadOptions, addrs ...string) time.Duration {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	start := time.Now()
	if err := node.Download(ctx, addrs, opts); err != nil {
		t.Fatalf("Download: %v", err)
	}
	return time.Since(start)
}

// A peer that claims everything and then never answers must not hold
// the download hostage: after RequestTimeout its pieces are freed
// for the other peer, without waiting for the silence timeout and
// without endgame duplication (disabled here to isolate the
// mechanism under test).
func TestRequestTimeoutFreesPiecesForOtherPeer(t *testing.T) {
	data := fixtureData(256) // 4 pieces of 64
	m, src := fixtureManifest(t, data, 64)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })

	// The silent peer announces first and takes all 4 requests;
	// the answering peer announces late, so initially it can only
	// watch every piece sit in flight from the silent peer.
	silent := startScriptedPeer(t, m, data, 0, nil)
	fast := startScriptedPeer(t, m, data, 200*time.Millisecond, answerInstantly)

	elapsed := downloadWith(t, leecher, DownloadOptions{
		NoEndgame:      true,
		RequestTimeout: 400 * time.Millisecond,
		PeerTimeout:    30 * time.Second,
	}, silent.addr, fast.addr)
	assembleAndCheck(t, leecher, data)
	if elapsed > 5*time.Second {
		t.Fatalf("download took %v; request timeout did not free the pieces", elapsed)
	}
	stats := leecher.Stats()
	if stats.RequestsTimedOut == 0 {
		t.Fatal("no request timed out; pieces were not freed by the reaper")
	}
	if stats.EndgameDuplicates != 0 {
		t.Fatalf("endgame duplicates = %d with NoEndgame set", stats.EndgameDuplicates)
	}
	// Once the fast peer delivers, the abandoned requests to the
	// silent peer are withdrawn with cancels.
	select {
	case <-silent.cancels:
	case <-time.After(2 * time.Second):
		t.Fatal("silent peer never received a cancel for its abandoned requests")
	}
}

// Endgame: once every missing piece is in flight from a slow peer,
// a late-joining fast peer duplicate-requests the tail instead of
// idling, the first copies win, and the slow peer's requests are
// cancelled — all well before any request timeout.
func TestEndgameDuplicatesTailAndCancelsLoser(t *testing.T) {
	data := fixtureData(128) // 2 pieces of 64
	m, src := fixtureManifest(t, data, 64)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })

	slow := startScriptedPeer(t, m, data, 0, answerAfter(3*time.Second))
	fast := startScriptedPeer(t, m, data, 200*time.Millisecond, answerInstantly)

	elapsed := downloadWith(t, leecher, DownloadOptions{
		RequestTimeout: 30 * time.Second, // timeout must not be the mechanism
		PeerTimeout:    30 * time.Second,
	}, slow.addr, fast.addr)
	assembleAndCheck(t, leecher, data)
	if elapsed > 2*time.Second {
		t.Fatalf("download took %v; endgame did not beat the slow peer", elapsed)
	}
	stats := leecher.Stats()
	if stats.EndgameDuplicates == 0 {
		t.Fatal("no endgame duplicates issued")
	}
	if stats.RequestsTimedOut != 0 {
		t.Fatalf("requests timed out = %d, want 0 (endgame, not timeout)", stats.RequestsTimedOut)
	}
	select {
	case <-slow.cancels:
	case <-time.After(2 * time.Second):
		t.Fatal("slow peer never received a cancel for the losing requests")
	}
	if stats.CancelsSent == 0 {
		t.Fatal("CancelsSent = 0 after endgame win")
	}
}

// With NoEndgame the same setup issues no duplicates: the download
// simply waits for the slow peer's copies.
func TestNoEndgameIssuesNoDuplicates(t *testing.T) {
	data := fixtureData(128)
	m, src := fixtureManifest(t, data, 64)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })

	slow := startScriptedPeer(t, m, data, 0, answerAfter(600*time.Millisecond))
	fast := startScriptedPeer(t, m, data, 200*time.Millisecond, answerInstantly)

	downloadWith(t, leecher, DownloadOptions{
		NoEndgame:      true,
		RequestTimeout: 30 * time.Second,
		PeerTimeout:    30 * time.Second,
	}, slow.addr, fast.addr)
	assembleAndCheck(t, leecher, data)
	if got := leecher.Stats().EndgameDuplicates; got != 0 {
		t.Fatalf("endgame duplicates = %d with NoEndgame set", got)
	}
}

func TestDownloadOptionsDefaults(t *testing.T) {
	opts := DownloadOptions{}.withDefaults()
	if opts.MaxInFlightPerPeer != 4 {
		t.Fatalf("MaxInFlightPerPeer = %d, want 4", opts.MaxInFlightPerPeer)
	}
	if opts.PeerTimeout != 2*time.Minute {
		t.Fatalf("PeerTimeout = %v, want 2m", opts.PeerTimeout)
	}
	if opts.RequestTimeout != 30*time.Second {
		t.Fatalf("RequestTimeout = %v, want 30s", opts.RequestTimeout)
	}
}

// The reaper's two stages, driven directly: first pass abandons an
// overdue request (piece freed, slot still occupied, no cancel);
// a second timeout with nobody else fetching cancels it outright
// and returns the piece to the pool.
func TestExpireRequestsAbandonsThenCancels(t *testing.T) {
	data := fixtureData(128)
	m, src := fixtureManifest(t, data, 64)
	node := fixtureNode(t, m, src, func(int) bool { return false })

	// A real handshaken pipe so the cancel has somewhere to go.
	root, err := peer.RootHashFromHex(m.RootHash)
	if err != nil {
		t.Fatal(err)
	}
	endA, endB := net.Pipe()
	idA, _ := peer.NewPeerID()
	idB, _ := peer.NewPeerID()
	type result struct {
		c   *peer.Conn
		err error
	}
	results := make(chan result, 2)
	go func() { c, err := peer.ExchangeHandshake(endA, root, idA, 5*time.Second); results <- result{c, err} }()
	go func() { c, err := peer.ExchangeHandshake(endB, root, idB, 5*time.Second); results <- result{c, err} }()
	var conns []*peer.Conn
	for i := 0; i < 2; i++ {
		r := <-results
		if r.err != nil {
			t.Fatal(r.err)
		}
		conns = append(conns, r.c)
	}
	ours, theirs := conns[0], conns[1]
	defer ours.Close()
	defer theirs.Close()

	d := &download{
		node:      node,
		opts:      DownloadOptions{RequestTimeout: time.Second}.withDefaults(),
		wanted:    []int{0, 1},
		wantedSet: map[int]bool{0: true, 1: true},
		picker:    NewPicker(len(m.Pieces)),
		inflight:  make(map[int]map[*dlPeer]time.Time),
		peers:     make(map[*dlPeer]struct{}),
	}
	p := &dlPeer{
		conn:      ours,
		session:   peer.NewSession(len(m.Pieces)),
		claimed:   make([]bool, len(m.Pieces)),
		mine:      make(map[int]bool),
		abandoned: make(map[int]time.Time),
		wake:      make(chan struct{}, 1),
	}
	d.peers[p] = struct{}{}
	t0 := time.Now()
	d.claimLocked(p, 0, t0)

	// Before the deadline: nothing happens.
	d.expireRequests(t0.Add(500 * time.Millisecond))
	if len(d.inflight[0]) != 1 {
		t.Fatal("request expired before its timeout")
	}

	// First timeout: abandoned, freed for others, slot retained.
	d.expireRequests(t0.Add(1500 * time.Millisecond))
	if len(d.inflight[0]) != 0 {
		t.Fatal("timed-out request still in flight")
	}
	if !p.mine[0] {
		t.Fatal("abandoned request freed the pipeline slot; slow peer would be fed more work")
	}
	if _, ok := p.abandoned[0]; !ok {
		t.Fatal("abandoned mark not recorded")
	}
	if got := node.Stats().RequestsTimedOut; got != 1 {
		t.Fatalf("RequestsTimedOut = %d, want 1", got)
	}

	// Second timeout, nobody else fetching: cancel + pool.
	// net.Pipe is unbuffered, so read the cancel concurrently.
	cancelSeen := make(chan *peer.Message, 1)
	go func() {
		msg, err := theirs.Recv()
		if err == nil {
			cancelSeen <- msg
		}
	}()
	d.expireRequests(t0.Add(3 * time.Second))
	if p.mine[0] {
		t.Fatal("second timeout did not return the piece to the pool")
	}
	select {
	case msg := <-cancelSeen:
		if msg.Type != peer.MsgCancel {
			t.Fatalf("got %s, want cancel", msg.Type)
		}
		if index, err := msg.Index(); err != nil || index != 0 {
			t.Fatalf("cancel index = %d, %v; want 0", index, err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no cancel sent on second timeout")
	}
	if got := node.Stats().CancelsSent; got != 1 {
		t.Fatalf("CancelsSent = %d, want 1", got)
	}
}

// A duplicate copy of a piece (the endgame loser arriving before
// its cancel lands) is stored once and reported once.
func TestDuplicatePieceArrivalReportedOnce(t *testing.T) {
	data := fixtureData(128)
	m, src := fixtureManifest(t, data, 64)
	node := fixtureNode(t, m, src, func(int) bool { return false })

	var mu sync.Mutex
	var progress [][2]int
	d := &download{
		node: node,
		opts: DownloadOptions{OnProgress: func(have, total int) {
			mu.Lock()
			progress = append(progress, [2]int{have, total})
			mu.Unlock()
		}}.withDefaults(),
		wanted:    []int{0, 1},
		wantedSet: map[int]bool{0: true, 1: true},
		picker:    NewPicker(len(m.Pieces)),
		inflight:  make(map[int]map[*dlPeer]time.Time),
		peers:     make(map[*dlPeer]struct{}),
	}
	root, err := peer.RootHashFromHex(m.RootHash)
	if err != nil {
		t.Fatal(err)
	}
	endA, endB := net.Pipe()
	idA, _ := peer.NewPeerID()
	idB, _ := peer.NewPeerID()
	go func() { _, _ = peer.ExchangeHandshake(endB, root, idB, 5*time.Second) }()
	conn, err := peer.ExchangeHandshake(endA, root, idA, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	p := &dlPeer{
		conn:      conn,
		session:   peer.NewSession(len(m.Pieces)),
		claimed:   make([]bool, len(m.Pieces)),
		mine:      make(map[int]bool),
		abandoned: make(map[int]time.Time),
		wake:      make(chan struct{}, 1),
	}
	d.peers[p] = struct{}{}
	d.claimLocked(p, 0, time.Now())

	msg, err := peer.NewPiece(0, data[:64])
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := d.handle(context.Background(), p, msg); err != nil {
			t.Fatalf("handle piece copy %d: %v", i, err)
		}
	}
	if got := node.Store().Count(); got != 1 {
		t.Fatalf("stored pieces = %d, want 1", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(progress) != 1 || progress[0] != [2]int{1, 2} {
		t.Fatalf("progress = %v, want exactly [[1 2]]", progress)
	}
}
