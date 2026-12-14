package swarm

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDownloadOnlyWantedPieces(t *testing.T) {
	data := fixtureData(640) // 10 pieces of 64
	m, src := fixtureManifest(t, data, 64)
	seeder := fixtureNode(t, m, src, nil)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })

	var mu sync.Mutex
	var progress [][2]int
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	// Unsorted with a duplicate: normalised before use.
	err := leecher.Download(ctx, []string{serve(t, seeder)}, DownloadOptions{
		Wanted: []int{9, 2, 5, 2},
		OnProgress: func(have, total int) {
			mu.Lock()
			progress = append(progress, [2]int{have, total})
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := range m.Pieces {
		want := i == 2 || i == 5 || i == 9
		if leecher.Store().Has(i) != want {
			t.Errorf("piece %d held=%v, want %v", i, leecher.Store().Has(i), want)
		}
	}
	if leecher.Store().Complete() {
		t.Fatal("selective download completed the whole store")
	}
	// Exactly the wanted bytes crossed the wire — no unwanted piece
	// was ever requested.
	if got := leecher.Stats().Downloaded; got != 3*64 {
		t.Fatalf("downloaded %d bytes, want %d", got, 3*64)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(progress) != 3 {
		t.Fatalf("progress %v, want 3 calls", progress)
	}
	for i, p := range progress {
		if p != [2]int{i + 1, 3} {
			t.Fatalf("progress[%d] = %v, want {%d 3}", i, p, i+1)
		}
	}
}

func TestDownloadWantedAlreadyHeldOrEmptyNeedsNoPeers(t *testing.T) {
	data := fixtureData(256) // 4 pieces
	m, src := fixtureManifest(t, data, 64)
	node := fixtureNode(t, m, src, func(i int) bool { return i == 1 })
	ctx := context.Background()
	if err := node.Download(ctx, nil, DownloadOptions{Wanted: []int{1}}); err != nil {
		t.Fatalf("already-held wanted: %v", err)
	}
	// Empty non-nil Wanted is "nothing", not "everything".
	if err := node.Download(ctx, nil, DownloadOptions{Wanted: []int{}}); err != nil {
		t.Fatalf("empty wanted: %v", err)
	}
	if node.Store().Count() != 1 {
		t.Fatalf("held %d pieces, want the original 1", node.Store().Count())
	}
	// Missing wanted pieces with no peers is still an error, and
	// counts only the wanted set.
	err := node.Download(ctx, nil, DownloadOptions{Wanted: []int{1, 3}})
	if err == nil || !strings.Contains(err.Error(), "1 of 2 wanted") {
		t.Fatalf("err = %v, want wanted-count error", err)
	}
}

func TestDownloadRejectsOutOfRangeWanted(t *testing.T) {
	data := fixtureData(128)
	m, src := fixtureManifest(t, data, 64)
	node := fixtureNode(t, m, src, nil)
	for _, wanted := range [][]int{{-1}, {2}, {0, 99}} {
		if err := node.Download(context.Background(), nil, DownloadOptions{Wanted: wanted}); err == nil {
			t.Errorf("Wanted %v accepted", wanted)
		}
	}
}

func TestSelectiveDownloadResumesFromHeldPieces(t *testing.T) {
	data := fixtureData(640)
	m, src := fixtureManifest(t, data, 64)
	seeder := fixtureNode(t, m, src, nil)
	// Piece 4 already held from an earlier interrupted selective get.
	leecher := fixtureNode(t, m, src, func(i int) bool { return i == 4 })
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := leecher.Download(ctx, []string{serve(t, seeder)}, DownloadOptions{
		Wanted: []int{4, 6},
	}); err != nil {
		t.Fatal(err)
	}
	if !leecher.Store().HasAll([]int{4, 6}) || leecher.Store().Count() != 2 {
		t.Fatalf("held %d pieces, want exactly {4,6}", leecher.Store().Count())
	}
	if got := leecher.Stats().Downloaded; got != 64 {
		t.Fatalf("downloaded %d bytes, want only the missing piece (64)", got)
	}
}
