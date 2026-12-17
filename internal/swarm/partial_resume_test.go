package swarm

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/peer"
)

// seedPartial writes the first n blocks of piece 0 into node's
// store, as an interrupted earlier run would have left them.
func seedPartial(t *testing.T, node *Node, data []byte, blockSize, n int, corrupt bool) {
	t.Helper()
	for i := 0; i < n; i++ {
		begin := i * blockSize
		block := append([]byte(nil), data[begin:begin+blockSize]...)
		if corrupt && i == 0 {
			block[0] ^= 0xFF
		}
		if err := node.Store().AppendPartialBlock(0, blockSize, begin, block); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDownloadResumesPersistedBlocks(t *testing.T) {
	data := fixtureData(300000) // pieces of 256 KiB + short tail
	m, src := fixtureManifest(t, data, 256*1024)
	seeder := fixtureNode(t, m, src, nil)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })
	seedPartial(t, leecher, data, 16*1024, 6, false)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := leecher.Download(ctx, []string{serve(t, seeder)},
		DownloadOptions{BlockSize: 16 * 1024}); err != nil {
		t.Fatal(err)
	}
	assembleAndCheck(t, leecher, data)
	stats := leecher.Stats()
	if stats.BlocksResumed != 6 {
		t.Errorf("BlocksResumed = %d, want 6", stats.BlocksResumed)
	}
	// 19 blocks in total, 6 resumed: only 13 cross the wire.
	if stats.BlocksReceived != 13 {
		t.Errorf("BlocksReceived = %d, want 13", stats.BlocksReceived)
	}
	if want := int64(len(data)) - 6*16*1024; stats.Downloaded != want {
		t.Errorf("Downloaded = %d, want %d", stats.Downloaded, want)
	}
	if got := leecher.Store().PartialIndexes(); len(got) != 0 {
		t.Errorf("partial files left after completion: %v", got)
	}
}

func TestInterruptedDownloadPersistsBlocks(t *testing.T) {
	data := fixtureData(100000) // one piece, 7 blocks of 16 KiB
	m, src := fixtureManifest(t, data, 256*1024)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })
	// Peer exchange would redial the stalling peer from the known
	// registry on the second download and hang on its handshake;
	// gossip is not what this test is about.
	leecher.ConfigurePeerExchange(false)

	// A peer that answers three blocks and then goes silent.
	var answered atomic.Int64
	stalling := startBlockPeer(t, m, data, 0,
		func(c *peer.Conn, r peer.BlockRequest, block []byte) error {
			if answered.Add(1) > 3 {
				time.Sleep(30 * time.Second)
				return nil
			}
			return c.SendBlock(r.Index, r.Begin, block)
		})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- leecher.Download(ctx, []string{stalling.addr},
			DownloadOptions{BlockSize: 16 * 1024})
	}()
	// Wait until the three answered blocks are persisted, then
	// interrupt the download the way Ctrl-C would.
	deadline := time.Now().Add(10 * time.Second)
	for {
		if p, ok, err := leecher.Store().LoadPartial(0, 16*1024); err == nil && ok && p.Received() == 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("blocks were not persisted during the download")
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	if err := <-done; err == nil {
		t.Fatal("interrupted download reported success")
	}
	if got := leecher.Store().PartialIndexes(); len(got) != 1 {
		t.Fatalf("partial files after interrupt: %v", got)
	}

	// The next run resumes from the persisted blocks.
	seeder := fixtureNode(t, m, src, nil)
	ctx2, cancel2 := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel2()
	if err := leecher.Download(ctx2, []string{serve(t, seeder)},
		DownloadOptions{BlockSize: 16 * 1024}); err != nil {
		t.Fatal(err)
	}
	assembleAndCheck(t, leecher, data)
	stats := leecher.Stats()
	if stats.BlocksResumed != 3 {
		t.Errorf("BlocksResumed = %d, want 3", stats.BlocksResumed)
	}
	if stats.BlocksReceived != 7 { // 3 before the interrupt, 4 after
		t.Errorf("BlocksReceived = %d, want 7", stats.BlocksReceived)
	}
}

func TestResumedCorruptBlocksNotBlamedOnPeer(t *testing.T) {
	data := fixtureData(100000) // one piece, 7 blocks of 16 KiB
	m, src := fixtureManifest(t, data, 256*1024)
	seeder := fixtureNode(t, m, src, nil)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })
	// Three resumed blocks, the first corrupt: the assembly will
	// fail its hash, but the honest peer that supplied the rest
	// must not be dropped as the corrupt sender — with only one
	// peer, dropping it would fail the download outright.
	seedPartial(t, leecher, data, 16*1024, 3, true)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := leecher.Download(ctx, []string{serve(t, seeder)},
		DownloadOptions{BlockSize: 16 * 1024}); err != nil {
		t.Fatal(err)
	}
	assembleAndCheck(t, leecher, data)
	stats := leecher.Stats()
	if stats.BlocksResumed != 3 {
		t.Errorf("BlocksResumed = %d, want 3", stats.BlocksResumed)
	}
	// 4 blocks to complete the doomed assembly, then all 7 again.
	if stats.BlocksReceived != 11 {
		t.Errorf("BlocksReceived = %d, want 11", stats.BlocksReceived)
	}
	if got := leecher.Store().PartialIndexes(); len(got) != 0 {
		t.Errorf("corrupt partial left behind: %v", got)
	}
	// Unattributable corruption bans nobody: the bad block may
	// have come from disk, not from this run's peer.
	if active, banned, _, _ := leecher.bans.snapshot(time.Now()); active != 0 || banned != 0 {
		t.Errorf("resumed corruption banned a peer: active=%d imposed=%d", active, banned)
	}
}

func TestNoPartialResumeIgnoresSavedBlocks(t *testing.T) {
	data := fixtureData(100000) // one piece, 7 blocks of 16 KiB
	m, src := fixtureManifest(t, data, 256*1024)
	seeder := fixtureNode(t, m, src, nil)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })
	seedPartial(t, leecher, data, 16*1024, 3, false)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := leecher.Download(ctx, []string{serve(t, seeder)},
		DownloadOptions{BlockSize: 16 * 1024, NoPartialResume: true}); err != nil {
		t.Fatal(err)
	}
	assembleAndCheck(t, leecher, data)
	stats := leecher.Stats()
	if stats.BlocksResumed != 0 {
		t.Errorf("BlocksResumed = %d, want 0", stats.BlocksResumed)
	}
	if stats.BlocksReceived != 7 {
		t.Errorf("BlocksReceived = %d, want 7", stats.BlocksReceived)
	}
}
