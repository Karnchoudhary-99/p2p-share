package swarm

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// webSeedServer serves data with Range support and records the
// ranges asked for.
func webSeedServer(t *testing.T, data []byte) (*httptest.Server, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var ranges []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		ranges = append(ranges, r.Header.Get("Range"))
		mu.Unlock()
		http.ServeContent(w, r, "data.bin", time.Time{}, bytes.NewReader(data))
	}))
	t.Cleanup(srv.Close)
	return srv, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), ranges...)
	}
}

func TestDownloadFromWebSeedOnly(t *testing.T) {
	data := fixtureData(1000)
	m, src := fixtureManifest(t, data, 64)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })
	srv, ranges := webSeedServer(t, data)

	var mu sync.Mutex
	progress := 0
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err := leecher.Download(ctx, nil, DownloadOptions{
		WebSeeds: []string{srv.URL + "/data.bin"},
		OnProgress: func(have, total int) {
			mu.Lock()
			progress++
			mu.Unlock()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	assembleAndCheck(t, leecher, data)
	s := leecher.Stats()
	if s.WebSeedPieces != int64(len(m.Pieces)) || s.WebSeedBytes != int64(len(data)) {
		t.Fatalf("web seed stats = %d pieces/%d bytes, want %d/%d",
			s.WebSeedPieces, s.WebSeedBytes, len(m.Pieces), len(data))
	}
	if s.Downloaded != int64(len(data)) || s.WebSeedFailures != 0 {
		t.Fatalf("downloaded=%d failures=%d, want %d/0", s.Downloaded, s.WebSeedFailures, len(data))
	}
	if got := len(ranges()); got != len(m.Pieces) {
		t.Fatalf("seed saw %d requests, want one per piece (%d)", got, len(m.Pieces))
	}
	mu.Lock()
	defer mu.Unlock()
	if progress != len(m.Pieces) {
		t.Fatalf("progress called %d times, want %d", progress, len(m.Pieces))
	}
}

// A seed hosting the wrong content fails every piece; the next seed
// covers them and the download still completes.
func TestWebSeedFailover(t *testing.T) {
	data := fixtureData(320)
	m, src := fixtureManifest(t, data, 64)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })
	// Same size as the real content, different bytes.
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		other := bytes.Repeat([]byte{0xAB}, len(data))
		http.ServeContent(w, r, "data.bin", time.Time{}, bytes.NewReader(other))
	}))
	defer bad.Close()
	good, _ := webSeedServer(t, data)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err := leecher.Download(ctx, nil, DownloadOptions{
		WebSeeds:       []string{bad.URL, good.URL},
		WebSeedWorkers: 1, // deterministic rotation: bad first each time
	})
	if err != nil {
		t.Fatal(err)
	}
	assembleAndCheck(t, leecher, data)
	if s := leecher.Stats(); s.WebSeedFailures != int64(len(m.Pieces)) {
		t.Fatalf("failures = %d, want one per piece (%d)", s.WebSeedFailures, len(m.Pieces))
	}
}

// Every seed broken and no peers: a clear exhausted-sources error,
// and nothing unverified in the store.
func TestWebSeedsExhausted(t *testing.T) {
	data := fixtureData(320)
	m, src := fixtureManifest(t, data, 64)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err := leecher.Download(ctx, nil, DownloadOptions{WebSeeds: []string{srv.URL}})
	if err == nil || !strings.Contains(err.Error(), "exhausted") {
		t.Fatalf("err = %v, want exhausted-sources error", err)
	}
	if leecher.Store().Count() != 0 {
		t.Fatalf("store holds %d pieces from a 404 seed", leecher.Store().Count())
	}
}

// A peer holding only half the pieces plus a web seed: the seed
// covers what the peer cannot, without the download stalling on
// pieces in flight from the peer.
func TestWebSeedComplementsPartialPeer(t *testing.T) {
	data := fixtureData(1024)
	m, src := fixtureManifest(t, data, 64)
	half := len(m.Pieces) / 2
	peer := fixtureNode(t, m, src, func(i int) bool { return i < half })
	leecher := fixtureNode(t, m, src, func(int) bool { return false })
	srv, _ := webSeedServer(t, data)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err := leecher.Download(ctx, []string{serve(t, peer)}, DownloadOptions{
		WebSeeds: []string{srv.URL},
	})
	if err != nil {
		t.Fatal(err)
	}
	assembleAndCheck(t, leecher, data)
	if s := leecher.Stats(); s.WebSeedPieces == 0 {
		t.Fatal("web seed contributed nothing alongside a partial peer")
	}
}

// Selective download over a web seed fetches only the wanted ranges.
func TestWebSeedSelective(t *testing.T) {
	data := fixtureData(640) // 10 pieces of 64
	m, src := fixtureManifest(t, data, 64)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })
	srv, ranges := webSeedServer(t, data)

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	err := leecher.Download(ctx, nil, DownloadOptions{
		WebSeeds: []string{srv.URL},
		Wanted:   []int{2, 3},
	})
	if err != nil {
		t.Fatal(err)
	}
	if leecher.Store().Count() != 2 {
		t.Fatalf("store holds %d pieces, want exactly the 2 wanted", leecher.Store().Count())
	}
	for _, r := range ranges() {
		if r != "bytes=128-191" && r != "bytes=192-255" {
			t.Fatalf("seed was asked for unwanted range %q", r)
		}
	}
}

func TestDownloadRejectsBadWebSeedURL(t *testing.T) {
	data := fixtureData(128)
	m, src := fixtureManifest(t, data, 64)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })
	err := leecher.Download(context.Background(), nil, DownloadOptions{
		WebSeeds: []string{"ftp://example.com/data.bin"},
	})
	if err == nil || !strings.Contains(err.Error(), "scheme") {
		t.Fatalf("err = %v, want scheme validation error", err)
	}
}
