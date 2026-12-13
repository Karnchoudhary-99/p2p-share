package swarm

import (
	"testing"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/peer"
)

func TestStatsAccountsTransfers(t *testing.T) {
	data := fixtureData(256) // 4 pieces of 64
	m, src := fixtureManifest(t, data, 64)
	seeder := fixtureNode(t, m, src, nil)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })
	addr := serve(t, seeder)
	mustDownload(t, leecher, addr)

	// The leecher received the whole file exactly once.
	ls := leecher.Stats()
	if ls.Downloaded != int64(len(data)) {
		t.Fatalf("leecher downloaded = %d, want %d", ls.Downloaded, len(data))
	}
	if ls.Uploaded != 0 {
		t.Fatalf("leecher uploaded = %d, want 0 (seeder wanted nothing)", ls.Uploaded)
	}

	// The seeder sent the whole file; totals survive even if the
	// leecher has already disconnected by the time we look.
	deadline := time.Now().Add(2 * time.Second)
	for {
		ss := seeder.Stats()
		if ss.Uploaded == int64(len(data)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("seeder uploaded = %d, want %d", ss.Uploaded, len(data))
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestStatsShowsChokeAndInterest(t *testing.T) {
	data := fixtureData(256)
	m, src := fixtureManifest(t, data, 64)
	seeder := fixtureNode(t, m, src, nil)
	addr := serve(t, seeder)
	c := dialRaw(t, addr, m)

	// Connected but uninterested: choked, zero transfers.
	s := seeder.Stats()
	if len(s.Peers) != 1 {
		t.Fatalf("peers = %d, want 1", len(s.Peers))
	}
	if s.Peers[0].Interested || !s.Peers[0].Choked {
		t.Fatalf("fresh peer interested=%v choked=%v, want false/true",
			s.Peers[0].Interested, s.Peers[0].Choked)
	}

	if err := c.SendInterested(); err != nil {
		t.Fatal(err)
	}
	msg, err := c.Recv()
	if err != nil || msg.Type != peer.MsgUnchoke {
		t.Fatalf("after interested = %v %v, want unchoke", msg, err)
	}
	s = seeder.Stats()
	if !s.Peers[0].Interested || s.Peers[0].Choked {
		t.Fatalf("interested peer interested=%v choked=%v, want true/false",
			s.Peers[0].Interested, s.Peers[0].Choked)
	}
	if s.Peers[0].Addr == "" {
		t.Fatal("peer stats missing address")
	}
}
