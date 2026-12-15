package swarm

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
	"github.com/Karnchoudhary-99/p2p-share/internal/peer"
)

// complementarySwarm builds two serving nodes that each hold half
// the pieces and know about each other through peer exchange:
// odds connects outbound to evens, each gossips its advertised
// address, and evens remembers odds. A leecher dialling only
// evens can complete only by discovering odds through gossip.
func complementarySwarm(t *testing.T) (m *manifest.Manifest, src, evensAddr, oddsAddr string) {
	t.Helper()
	data := fixtureData(640)
	m, src = fixtureManifest(t, data, 64)
	evens := fixtureNode(t, m, src, func(i int) bool { return i%2 == 0 })
	odds := fixtureNode(t, m, src, func(i int) bool { return i%2 == 1 })
	evensAddr = serve(t, evens)
	oddsAddr = serve(t, odds)
	if err := evens.ConfigureAdvertiseAddr(evensAddr); err != nil {
		t.Fatal(err)
	}
	if err := odds.ConfigureAdvertiseAddr(oddsAddr); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = odds.Connect(ctx, evensAddr) }()
	// Wait until the gossip has landed: evens must know odds
	// before a leecher arrives, or the test proves nothing.
	deadline := time.Now().Add(5 * time.Second)
	for {
		known := evens.KnownPeers()
		if len(known) == 1 && known[0] == oddsAddr {
			return m, src, evensAddr, oddsAddr
		}
		if time.Now().After(deadline) {
			t.Fatalf("evens never learned odds via peer exchange; known=%v", known)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestDownloadDiscoversPeersViaPeerExchange(t *testing.T) {
	m, src, evensAddr, _ := complementarySwarm(t)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })

	// One starting peer, holding only half the pieces. Completion
	// is impossible without dialling the gossiped second peer.
	mustDownload(t, leecher, evensAddr)
	assembleAndCheck(t, leecher, fixtureData(640))

	s := leecher.Stats()
	if s.PeerExchangeLearned == 0 || s.PeerExchangeDialed == 0 {
		t.Fatalf("stats learned=%d dialed=%d, want both > 0", s.PeerExchangeLearned, s.PeerExchangeDialed)
	}
	if s.PeerExchangeReceived == 0 || s.PeerExchangeSent == 0 {
		t.Fatalf("stats sent=%d received=%d, want both > 0", s.PeerExchangeSent, s.PeerExchangeReceived)
	}
}

func TestDownloadWithoutPeerExchangeStaysWithStartingPeers(t *testing.T) {
	m, src, evensAddr, _ := complementarySwarm(t)

	for _, tc := range []struct {
		name  string
		setup func(n *Node) DownloadOptions
	}{
		{"gossip disabled", func(n *Node) DownloadOptions {
			n.ConfigurePeerExchange(false)
			return DownloadOptions{PeerTimeout: 400 * time.Millisecond}
		}},
		{"max peers cap", func(n *Node) DownloadOptions {
			// The starting peer fills the cap, so the gossiped
			// peer must not be dialled.
			return DownloadOptions{PeerTimeout: 400 * time.Millisecond, MaxPeers: 1}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			leecher := fixtureNode(t, m, src, func(int) bool { return false })
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			if err := leecher.Download(ctx, []string{evensAddr}, tc.setup(leecher)); err == nil {
				t.Fatal("download completed from half a swarm without peer exchange")
			}
			if leecher.Store().Complete() {
				t.Fatal("leecher complete despite missing half the pieces")
			}
			if got := leecher.Stats().PeerExchangeDialed; got != 0 {
				t.Fatalf("dialed %d gossiped peers, want 0", got)
			}
		})
	}
}

func TestMalformedPeerExchangeDropsPeer(t *testing.T) {
	data := fixtureData(512)
	m, src := fixtureManifest(t, data, 64)
	seeder := fixtureNode(t, m, src, nil)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })

	// A peer that gossips garbage must be dropped whole, and the
	// honest seeder still completes the download.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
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
		_ = c.SendBitfield(make([]byte, peer.BitfieldLength(len(m.Pieces))))
		// Length-prefixed entry that overruns the payload.
		_ = c.Send(&peer.Message{Type: peer.MsgPeerExchange, Payload: []byte{40, 'x'}})
		for {
			if _, err := c.Recv(); err != nil {
				return
			}
		}
	}()

	mustDownload(t, leecher, ln.Addr().String(), serve(t, seeder))
	assembleAndCheck(t, leecher, data)
}
