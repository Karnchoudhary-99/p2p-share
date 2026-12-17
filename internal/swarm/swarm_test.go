package swarm

import (
	"bytes"
	"context"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
	"github.com/Karnchoudhary-99/p2p-share/internal/peer"
	"github.com/Karnchoudhary-99/p2p-share/internal/store"
)

// fixtureData is deterministic non-repeating content, so pieces are
// all distinct and a swapped piece cannot verify by accident.
func fixtureData(n int) []byte {
	data := make([]byte, n)
	for i := range data {
		data[i] = byte(i*31 + i/7)
	}
	return data
}

func fixtureManifest(t *testing.T, data []byte, pieceSize int64) (*manifest.Manifest, string) {
	t.Helper()
	src := filepath.Join(t.TempDir(), "data.bin")
	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Build(src, pieceSize)
	if err != nil {
		t.Fatal(err)
	}
	return m, src
}

// fixtureNode builds a node holding exactly the pieces keep() accepts
// (all of them when keep is nil), imported from the source file.
func fixtureNode(t *testing.T, m *manifest.Manifest, src string, keep func(int) bool) *Node {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "pieces"), m)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range m.Pieces {
		if keep == nil || keep(p.Index) {
			if err := st.Put(p.Index, data[p.Offset:p.Offset+p.Length]); err != nil {
				t.Fatal(err)
			}
		}
	}
	node, err := New(m, st)
	if err != nil {
		t.Fatal(err)
	}
	return node
}

// serve starts node on a localhost listener and returns its address.
func serve(t *testing.T, node *Node) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = node.Serve(ctx, ln) }()
	return ln.Addr().String()
}

func mustDownload(t *testing.T, node *Node, addrs ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := node.Download(ctx, addrs, DownloadOptions{}); err != nil {
		t.Fatalf("Download: %v", err)
	}
}

func assembleAndCheck(t *testing.T, node *Node, want []byte) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "out.bin")
	if err := node.Store().Assemble(out); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("assembled %d bytes differ from original %d", len(got), len(want))
	}
}

func TestDownloadFromSeeder(t *testing.T) {
	data := fixtureData(1000) // 16 pieces of 64, last short
	m, src := fixtureManifest(t, data, 64)
	seeder := fixtureNode(t, m, src, nil)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })

	var progress [][2]int
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err := leecher.Download(ctx, []string{serve(t, seeder)}, DownloadOptions{
		OnProgress: func(have, total int) { progress = append(progress, [2]int{have, total}) },
	})
	if err != nil {
		t.Fatal(err)
	}
	if !leecher.Store().Complete() {
		t.Fatal("leecher incomplete after Download")
	}
	assembleAndCheck(t, leecher, data)
	if len(progress) != len(m.Pieces) {
		t.Fatalf("progress called %d times, want once per piece (%d)", len(progress), len(m.Pieces))
	}
	for i, p := range progress {
		if p[0] != i+1 || p[1] != len(m.Pieces) {
			t.Fatalf("progress[%d] = %v, want {%d %d}", i, p, i+1, len(m.Pieces))
		}
	}
}

func TestDownloadFromComplementaryPeers(t *testing.T) {
	// Neither peer is complete alone: one holds even pieces, the
	// other odd. Together they cover the file — the whole point of
	// rarest-first multi-peer download.
	data := fixtureData(640)
	m, src := fixtureManifest(t, data, 64)
	evens := fixtureNode(t, m, src, func(i int) bool { return i%2 == 0 })
	odds := fixtureNode(t, m, src, func(i int) bool { return i%2 == 1 })
	leecher := fixtureNode(t, m, src, func(int) bool { return false })

	mustDownload(t, leecher, serve(t, evens), serve(t, odds))
	assembleAndCheck(t, leecher, data)
}

func TestDownloadResumesFromPartialStore(t *testing.T) {
	data := fixtureData(512)
	m, src := fixtureManifest(t, data, 64)
	seeder := fixtureNode(t, m, src, nil)
	leecher := fixtureNode(t, m, src, func(i int) bool { return i < 3 })

	mustDownload(t, leecher, serve(t, seeder))
	assembleAndCheck(t, leecher, data)

	// Already complete: Download is a no-op even with no peers.
	if err := leecher.Download(context.Background(), nil, DownloadOptions{}); err != nil {
		t.Fatalf("complete store Download: %v", err)
	}
}

func TestDownloadFailsWithoutUsablePeers(t *testing.T) {
	data := fixtureData(256)
	m, src := fixtureManifest(t, data, 64)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })

	if err := leecher.Download(context.Background(), nil, DownloadOptions{}); err == nil {
		t.Fatal("Download with no peers succeeded")
	}
	// A peer that holds nothing cannot complete the file; Download
	// must fail (peer timeout) rather than hang. Short timeout keeps
	// the test fast.
	empty := fixtureNode(t, m, src, func(int) bool { return false })
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err := leecher.Download(ctx, []string{serve(t, empty)},
		DownloadOptions{PeerTimeout: 300 * time.Millisecond})
	if err == nil {
		t.Fatal("Download from an empty peer succeeded")
	}
	if leecher.Store().Count() != 0 {
		t.Fatal("pieces appeared from an empty peer")
	}
}

// fakePeer serves one connection claiming every piece, then answers
// requests with onRequest. It is how corrupt and stalling peers are
// simulated.
func fakePeer(t *testing.T, m *manifest.Manifest, onRequest func(c *peer.Conn, index int) error) string {
	t.Helper()
	return fakePeerOn(t, "127.0.0.1:0", m, onRequest)
}

// fakePeerOn is fakePeer bound to a specific listen address, for
// tests that need the fake on a different IP than the honest
// peer (peer bans key on IP, so a corrupt fake sharing
// 127.0.0.1 with the seeder would ban the seeder's address
// too). It skips the test when the address cannot be bound
// (127.0.0.2 is loopback on Linux but not everywhere).
func fakePeerOn(t *testing.T, listen string, m *manifest.Manifest, onRequest func(c *peer.Conn, index int) error) string {
	t.Helper()
	ln, err := net.Listen("tcp", listen)
	if err != nil {
		t.Skipf("cannot listen on %s: %v", listen, err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		raw, err := ln.Accept()
		if err != nil {
			return
		}
		root, err := peer.RootHashFromHex(m.RootHash)
		if err != nil {
			return
		}
		id, err := peer.NewPeerID()
		if err != nil {
			return
		}
		c, err := peer.ExchangeHandshake(raw, root, id, HandshakeTimeout)
		if err != nil {
			return
		}
		defer c.Close()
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
			if msg.Type == peer.MsgRequest || msg.Type == peer.MsgBlockRequest {
				// Test pieces fit in one block; a block request is
				// answered like a whole-piece one.
				var index int
				var err error
				if msg.Type == peer.MsgRequest {
					index, err = msg.Index()
				} else {
					var r peer.BlockRequest
					r, err = msg.BlockRange()
					index = r.Index
				}
				if err != nil || onRequest(c, index) != nil {
					return
				}
			}
		}
	}()
	return ln.Addr().String()
}

func TestCorruptPeerDroppedGoodPeerCompletes(t *testing.T) {
	data := fixtureData(512)
	m, src := fixtureManifest(t, data, 64)
	seeder := fixtureNode(t, m, src, nil)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })
	// Bans off: corrupt and honest share 127.0.0.1 here, and a
	// ban would refuse the honest peer's dial too (the
	// documented shared-address cost). This test is about
	// dropping and completing; bans have their own tests.
	leecher.ConfigurePeerBans(0)

	corrupt := fakePeer(t, m, func(c *peer.Conn, index int) error {
		// Right length, wrong bytes: the hash check must reject it
		// and the peer must be dropped, freeing the piece for the
		// honest seeder.
		return c.SendPiece(index, bytes.Repeat([]byte{0xee}, int(m.Pieces[index].Length)))
	})
	mustDownload(t, leecher, corrupt, serve(t, seeder))
	assembleAndCheck(t, leecher, data)
}

func TestDownloadContextCancel(t *testing.T) {
	data := fixtureData(512)
	m, src := fixtureManifest(t, data, 64)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })
	// Claims everything, answers nothing.
	stalling := fakePeer(t, m, func(c *peer.Conn, index int) error { return nil })

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(300 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	err := leecher.Download(ctx, []string{stalling},
		DownloadOptions{PeerTimeout: time.Minute})
	if err == nil {
		t.Fatal("cancelled Download succeeded")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("cancel took %v", elapsed)
	}
}

func TestServeRejectsWrongSwarm(t *testing.T) {
	data := fixtureData(128)
	m, src := fixtureManifest(t, data, 64)
	seeder := fixtureNode(t, m, src, nil)
	addr := serve(t, seeder)

	raw, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	other, err := peer.RootHashFromHex("0000000000000000000000000000000000000000000000000000000000000001")
	if err != nil {
		t.Fatal(err)
	}
	id, _ := peer.NewPeerID()
	if _, err := peer.ExchangeHandshake(raw, other, id, HandshakeTimeout); err == nil {
		t.Fatal("handshake with wrong root hash accepted")
	}
}

func TestSeederServesOnlyHeldPieces(t *testing.T) {
	data := fixtureData(256) // 4 pieces of 64
	m, src := fixtureManifest(t, data, 64)
	partial := fixtureNode(t, m, src, func(i int) bool { return i == 1 })
	addr := serve(t, partial)

	raw, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	root, _ := peer.RootHashFromHex(m.RootHash)
	id, _ := peer.NewPeerID()
	c, err := peer.ExchangeHandshake(raw, root, id, HandshakeTimeout)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	// Bitfield first (only piece 1). The connection starts choked;
	// announcing interest earns an unchoke in a swarm this small.
	msg, err := c.Recv()
	if err != nil || msg.Type != peer.MsgBitfield {
		t.Fatalf("first message = %v %v, want bitfield", msg, err)
	}
	bf, err := msg.Bitfield(len(m.Pieces))
	if err != nil || !store.HasBit(bf, 1) || store.HasBit(bf, 0) {
		t.Fatalf("bitfield %08b err %v", bf, err)
	}
	if err := c.SendInterested(); err != nil {
		t.Fatal(err)
	}
	msg, err = c.Recv()
	if err != nil || msg.Type != peer.MsgUnchoke {
		t.Fatalf("second message = %v %v, want unchoke", msg, err)
	}

	// Held piece is served and verifies.
	if err := c.SendRequest(1); err != nil {
		t.Fatal(err)
	}
	msg, err = c.Recv()
	if err != nil || msg.Type != peer.MsgPiece {
		t.Fatalf("request reply = %v %v, want piece", msg, err)
	}
	index, pieceData, err := msg.PieceData()
	if err != nil || index != 1 || !m.VerifyPiece(1, pieceData) {
		t.Fatalf("served piece %d verifies=%v err=%v", index, m.VerifyPiece(1, pieceData), err)
	}

	// Unheld and out-of-range requests are ignored, not fatal: no
	// reply within a short deadline, and the connection still works.
	for _, bad := range []int{0, 99} {
		if err := c.SendRequest(bad); err != nil {
			t.Fatal(err)
		}
		c.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		if msg, err := c.Recv(); err == nil {
			t.Fatalf("request %d answered with %s", bad, msg.Type)
		}
		c.SetReadDeadline(time.Time{})
	}
	if err := c.SendRequest(1); err != nil {
		t.Fatal(err)
	}
	if msg, err := c.Recv(); err != nil || msg.Type != peer.MsgPiece {
		t.Fatalf("connection broken after ignored requests: %v %v", msg, err)
	}
}

func TestNewRejectsMismatchedStore(t *testing.T) {
	data := fixtureData(128)
	m, _ := fixtureManifest(t, data, 64)
	other, _ := fixtureManifest(t, fixtureData(999), 64)
	st, err := store.Open(filepath.Join(t.TempDir(), "pieces"), other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(m, st); err == nil {
		t.Fatal("node built from mismatched manifest and store")
	}
}

func TestStalledPeerDisconnectFreesPiecesForOtherPeer(t *testing.T) {
	// Regression: with 4 pieces and 2 requests in flight per peer,
	// both peers claim 2 pieces each. The honest seeder delivers its
	// 2 and goes idle (the rest are in flight from the staller); when
	// the staller disconnects, the seeder must be woken to request
	// the freed pieces instead of sleeping until its silence timeout.
	data := fixtureData(256) // 4 pieces of 64
	m, src := fixtureManifest(t, data, 64)
	seeder := fixtureNode(t, m, src, nil)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })

	var once sync.Once
	staller := fakePeer(t, m, func(c *peer.Conn, index int) error {
		once.Do(func() {
			go func() {
				time.Sleep(500 * time.Millisecond)
				c.Close()
			}()
		})
		return nil // never answers
	})

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	err := leecher.Download(ctx, []string{staller, serve(t, seeder)}, DownloadOptions{
		MaxInFlightPerPeer: 2,
		PeerTimeout:        time.Minute, // timeout must not be the rescue
	})
	if err != nil {
		t.Fatal(err)
	}
	assembleAndCheck(t, leecher, data)
}
