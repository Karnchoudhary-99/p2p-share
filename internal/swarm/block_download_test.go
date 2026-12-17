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

// blockPeer is a scripted block-serving peer: it claims every piece,
// unchokes, and lets the test decide each block request's fate.
// Requests are recorded for assertions.
type blockPeer struct {
	addr     string
	requests chan peer.BlockRequest
}

func startBlockPeer(t *testing.T, m *manifest.Manifest, data []byte,
	announceDelay time.Duration,
	answer func(c *peer.Conn, r peer.BlockRequest, block []byte) error) *blockPeer {
	t.Helper()
	return startBlockPeerOn(t, "127.0.0.1:0", m, data, announceDelay, answer)
}

// startBlockPeerOn is startBlockPeer bound to a specific listen
// address (see fakePeerOn for why), skipping when it cannot be
// bound.
func startBlockPeerOn(t *testing.T, listen string, m *manifest.Manifest, data []byte,
	announceDelay time.Duration,
	answer func(c *peer.Conn, r peer.BlockRequest, block []byte) error) *blockPeer {
	t.Helper()
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		t.Skipf("cannot listen on %s: %v", listen, err)
	}
	t.Cleanup(func() { ln.Close() })
	bp := &blockPeer{addr: ln.Addr().String(), requests: make(chan peer.BlockRequest, 4096)}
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
		bf := make([]byte, peer.BitfieldLength(len(m.Pieces)))
		for i := range m.Pieces {
			bf[i/8] |= 1 << (7 - uint(i%8))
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
			if msg.Type != peer.MsgBlockRequest {
				continue
			}
			r, err := msg.BlockRange()
			if err != nil {
				return
			}
			bp.requests <- r
			p := m.Pieces[r.Index]
			block := data[p.Offset+int64(r.Begin) : p.Offset+int64(r.Begin+r.Length)]
			if err := answer(c, r, block); err != nil {
				return
			}
		}
	}()
	return bp
}

func serveBlockHonestly(c *peer.Conn, r peer.BlockRequest, block []byte) error {
	return c.SendBlock(r.Index, r.Begin, block)
}

func TestBlockDownloadFromSeeder(t *testing.T) {
	data := fixtureData(300000) // pieces of 256 KiB + short tail
	m, src := fixtureManifest(t, data, 256*1024)
	seeder := fixtureNode(t, m, src, nil)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := leecher.Download(ctx, []string{serve(t, seeder)},
		DownloadOptions{BlockSize: 16 * 1024}); err != nil {
		t.Fatal(err)
	}
	assembleAndCheck(t, leecher, data)
	// 16 blocks for the full piece, 3 for the 37856-byte tail.
	if got := leecher.Stats().BlocksReceived; got != 19 {
		t.Errorf("BlocksReceived = %d, want 19", got)
	}
	if got := seeder.Stats().BlocksServed; got != 19 {
		t.Errorf("BlocksServed = %d, want 19", got)
	}
	if got := leecher.Stats().Downloaded; got != int64(len(data)) {
		t.Errorf("Downloaded = %d, want %d", got, len(data))
	}
}

func TestNoBlocksUsesWholePieces(t *testing.T) {
	data := fixtureData(300000)
	m, src := fixtureManifest(t, data, 256*1024)
	seeder := fixtureNode(t, m, src, nil)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := leecher.Download(ctx, []string{serve(t, seeder)},
		DownloadOptions{NoBlocks: true}); err != nil {
		t.Fatal(err)
	}
	assembleAndCheck(t, leecher, data)
	if got := leecher.Stats().BlocksReceived; got != 0 {
		t.Errorf("BlocksReceived = %d with NoBlocks, want 0", got)
	}
	if got := seeder.Stats().BlocksServed; got != 0 {
		t.Errorf("BlocksServed = %d with NoBlocks, want 0", got)
	}
}

// The point of blocks: a peer that leaves mid-piece does not waste
// the blocks it already sent. The next peer is asked only for the
// missing half.
func TestPartialPieceSurvivesPeerLeaving(t *testing.T) {
	data := fixtureData(65536) // one piece, 4 blocks of 16 KiB
	m, src := fixtureManifest(t, data, 65536)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })

	var mu sync.Mutex
	served := 0
	leaver := startBlockPeer(t, m, data, 0,
		func(c *peer.Conn, r peer.BlockRequest, block []byte) error {
			mu.Lock()
			served++
			n := served
			mu.Unlock()
			if n > 2 {
				// Leave mid-piece: two blocks sent, then gone.
				return errLeave
			}
			return c.SendBlock(r.Index, r.Begin, block)
		})
	finisher := startBlockPeer(t, m, data, 300*time.Millisecond, serveBlockHonestly)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := leecher.Download(ctx, []string{leaver.addr, finisher.addr},
		DownloadOptions{NoEndgame: true, BlockSize: 16 * 1024}); err != nil {
		t.Fatal(err)
	}
	assembleAndCheck(t, leecher, data)
	// The finisher must never be asked for the first two blocks:
	// they were already folded into the partial assembly.
	close(finisher.requests)
	for r := range finisher.requests {
		if r.Begin < 32768 {
			t.Errorf("finisher asked for already-held block at %d", r.Begin)
		}
	}
}

var errLeave = &leaveError{}

type leaveError struct{}

func (*leaveError) Error() string { return "leave" }

// A completed assembly that fails its hash, where one peer sent
// every block, drops that peer and re-fetches from an honest one.
func TestCorruptBlockSoleContributorDropped(t *testing.T) {
	data := fixtureData(65536)
	m, src := fixtureManifest(t, data, 65536)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })

	// The corrupt peer sits on 127.0.0.2 so its ban does not
	// refuse the honest peer's dial from the same address.
	corrupt := startBlockPeerOn(t, "127.0.0.2:0", m, data, 0,
		func(c *peer.Conn, r peer.BlockRequest, block []byte) error {
			if r.Begin == 0 {
				bad := append([]byte(nil), block...)
				bad[0] ^= 0xff
				return c.SendBlock(r.Index, r.Begin, bad)
			}
			return c.SendBlock(r.Index, r.Begin, block)
		})
	honest := startBlockPeer(t, m, data, 300*time.Millisecond, serveBlockHonestly)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := leecher.Download(ctx, []string{corrupt.addr, honest.addr},
		DownloadOptions{NoEndgame: true, BlockSize: 16 * 1024}); err != nil {
		t.Fatal(err)
	}
	assembleAndCheck(t, leecher, data)
	if got := leecher.Stats().BlocksReceived; got <= 4 {
		t.Errorf("BlocksReceived = %d, want the corrupt assembly plus re-fetch (>4)", got)
	}
	// The sole contributor is provably corrupt, so it is banned,
	// not merely dropped.
	if active, banned, _, _ := leecher.bans.snapshot(time.Now()); active != 1 || banned != 1 {
		t.Errorf("bans active=%d imposed=%d, want 1/1", active, banned)
	}
}

// A legacy peer (zero reserved bytes) is only ever sent whole-piece
// requests, and the download still completes.
func TestLegacyPeerGetsWholePieceRequests(t *testing.T) {
	data := fixtureData(1000)
	m, src := fixtureManifest(t, data, 256)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	root, _ := peer.RootHashFromHex(m.RootHash)
	sawBlockRequest := make(chan bool, 1)
	go func() {
		raw, err := ln.Accept()
		if err != nil {
			return
		}
		defer raw.Close()
		id, _ := peer.NewPeerID()
		// Legacy handshake: no capability bits. Written
		// synchronously before any message so the bitfield can
		// never race ahead of it on the stream; TCP buffers the
		// leecher's handshake while we write ours.
		if err := peer.WriteHandshake(raw, &peer.Handshake{RootHash: root, PeerID: id}); err != nil {
			return
		}
		if _, err := peer.ReadHandshake(raw); err != nil {
			return
		}
		// Speak with raw messages from here.
		bf := make([]byte, peer.BitfieldLength(len(m.Pieces)))
		for i := range m.Pieces {
			bf[i/8] |= 1 << (7 - uint(i%8))
		}
		_ = peer.WriteMessage(raw, peer.NewBitfield(bf))
		_ = peer.WriteMessage(raw, peer.NewUnchoke())
		for {
			msg, err := peer.ReadMessage(raw)
			if err != nil {
				return
			}
			if msg == nil {
				continue
			}
			switch msg.Type {
			case peer.MsgBlockRequest:
				select {
				case sawBlockRequest <- true:
				default:
				}
				return
			case peer.MsgRequest:
				index, err := msg.Index()
				if err != nil {
					return
				}
				p := m.Pieces[index]
				piece, err := peer.NewPiece(index, data[p.Offset:p.Offset+p.Length])
				if err != nil {
					return
				}
				if err := peer.WriteMessage(raw, piece); err != nil {
					return
				}
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := leecher.Download(ctx, []string{ln.Addr().String()},
		DownloadOptions{}); err != nil {
		t.Fatal(err)
	}
	assembleAndCheck(t, leecher, data)
	select {
	case <-sawBlockRequest:
		t.Fatal("legacy peer was sent a block request")
	default:
	}
	if got := leecher.Stats().BlocksReceived; got != 0 {
		t.Errorf("BlocksReceived = %d from legacy peer, want 0", got)
	}
}

// A piece larger than the wire payload cap cannot be sent whole at
// all; blocks make it servable.
func TestPieceLargerThanPayloadCapViaBlocks(t *testing.T) {
	size := peer.MaxPayloadSize + 1000
	data := fixtureData(size)
	m, src := fixtureManifest(t, data, int64(size))
	if len(m.Pieces) != 1 {
		t.Fatalf("pieces = %d, want 1", len(m.Pieces))
	}
	seeder := fixtureNode(t, m, src, nil)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })
	addr := serve(t, seeder)

	// Whole-piece mode cannot fetch it: the request is never even
	// issued, and the download fails when the peer goes silent
	// instead of hanging or truncating.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	err := leecher.Download(ctx, []string{addr}, DownloadOptions{
		NoBlocks: true, PeerTimeout: 500 * time.Millisecond,
	})
	cancel()
	if err == nil {
		t.Fatal("NoBlocks download of an oversize piece succeeded")
	}
	if leecher.Store().Count() != 0 {
		t.Fatal("oversize piece stored without blocks")
	}

	ctx, cancel = context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := leecher.Download(ctx, []string{addr}, DownloadOptions{}); err != nil {
		t.Fatal(err)
	}
	assembleAndCheck(t, leecher, data)
	if got := leecher.Stats().BlocksReceived; got < 1000 {
		t.Errorf("BlocksReceived = %d, want >1000 for a %d-byte piece", got, size)
	}
}
