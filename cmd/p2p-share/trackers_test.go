package main

import (
	"bytes"
	"context"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
	"github.com/Karnchoudhary-99/p2p-share/internal/store"
	"github.com/Karnchoudhary-99/p2p-share/internal/swarm"
	"github.com/Karnchoudhary-99/p2p-share/internal/tracker"
)

func TestNormalizeTrackersCanonicalisesAndDedupes(t *testing.T) {
	got, err := normalizeTrackers([]string{
		"http://127.0.0.1:6969",
		"http://127.0.0.1:6969/",
		"http://127.0.0.1:6969/announce",
		"https://tracker.example.com:8443",
		" https://tracker.example.com:8443/ ",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"http://127.0.0.1:6969", "https://tracker.example.com:8443"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("normalizeTrackers = %v, want %v", got, want)
	}
}

func TestNormalizeTrackersRejectsBadURL(t *testing.T) {
	for _, bad := range []string{"127.0.0.1:6969", "ftp://host", "http://", ""} {
		if _, err := normalizeTrackers([]string{"http://127.0.0.1:6969", bad}); err == nil {
			t.Errorf("normalizeTrackers accepted %q", bad)
		} else if !strings.Contains(err.Error(), "-tracker") {
			t.Errorf("error for %q does not name the flag: %v", bad, err)
		}
	}
	if got, err := normalizeTrackers(nil); err != nil || len(got) != 0 {
		t.Errorf("normalizeTrackers(nil) = %v, %v", got, err)
	}
}

func TestDedupeTrackersKeepsInvalidHints(t *testing.T) {
	got := dedupeTrackers([]string{
		"http://127.0.0.1:6969/",
		"",
		"not a url",
		"http://127.0.0.1:6969",
		"not a url",
	})
	want := []string{"http://127.0.0.1:6969", "not a url"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("dedupeTrackers = %v, want %v", got, want)
	}
}

// announceTo registers addr for rootHash on a fresh tracker
// server and returns its URL.
func announceTo(t *testing.T, rootHash, addr string) string {
	t.Helper()
	srv := httptest.NewServer(tracker.Handler(tracker.NewRegistry(0, 0)))
	t.Cleanup(srv.Close)
	client, err := tracker.NewClient(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Announce(context.Background(), tracker.Announce{
		RootHash: rootHash, Addr: addr,
		Event: tracker.EventStarted, Complete: true,
	}); err != nil {
		t.Fatal(err)
	}
	return srv.URL
}

func TestDiscoverFromTrackersMergesAllTrackers(t *testing.T) {
	root := strings.Repeat("ab", 32)
	// Peer A only on tracker 1, peer B only on tracker 2, peer C
	// on both: the merged answer is A, B, C exactly once each.
	tr1 := announceTo(t, root, "127.0.0.1:7001")
	announceMore(t, tr1, root, "127.0.0.1:7003")
	tr2 := announceTo(t, root, "127.0.0.1:7002")
	announceMore(t, tr2, root, "127.0.0.1:7003")

	var out bytes.Buffer
	peers, err := discoverFromTrackers(&out, []string{tr1, tr2, tr1 + "/"}, root)
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(peers)
	want := []string{"127.0.0.1:7001", "127.0.0.1:7002", "127.0.0.1:7003"}
	if !reflect.DeepEqual(peers, want) {
		t.Fatalf("peers = %v, want %v", peers, want)
	}
}

func announceMore(t *testing.T, trackerURL, rootHash, addr string) {
	t.Helper()
	client, err := tracker.NewClient(trackerURL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Announce(context.Background(), tracker.Announce{
		RootHash: rootHash, Addr: addr,
		Event: tracker.EventStarted, Complete: true,
	}); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverFromTrackersToleratesOneDeadTracker(t *testing.T) {
	root := strings.Repeat("cd", 32)
	live := announceTo(t, root, "127.0.0.1:7001")
	var out bytes.Buffer
	peers, err := discoverFromTrackers(&out,
		[]string{"http://127.0.0.1:1", live}, root)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(peers, []string{"127.0.0.1:7001"}) {
		t.Fatalf("peers = %v", peers)
	}
	if !strings.Contains(out.String(), "127.0.0.1:1") ||
		!strings.Contains(out.String(), "continuing with the others") {
		t.Fatalf("dead tracker not reported: %q", out.String())
	}
}

func TestDiscoverFromTrackersAllFail(t *testing.T) {
	root := strings.Repeat("ef", 32)
	var out bytes.Buffer
	_, err := discoverFromTrackers(&out,
		[]string{"http://127.0.0.1:1", "not a url"}, root)
	if err == nil {
		t.Fatal("all-dead trackers accepted")
	}
	for _, want := range []string{"all 2 tracker(s) failed", "127.0.0.1:1", "not a url"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q missing %q", err, want)
		}
	}
}

func TestStartAnnouncingAllAnnouncesAndWithdrawsEverywhere(t *testing.T) {
	root := strings.Repeat("12", 32)
	var urls []string
	for i := 0; i < 2; i++ {
		srv := httptest.NewServer(tracker.Handler(tracker.NewRegistry(0, 0)))
		t.Cleanup(srv.Close)
		urls = append(urls, srv.URL)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var out bytes.Buffer
	// A dead tracker and a duplicate spelling ride along: neither
	// may stop the two live announces.
	finish := startAnnouncingAll(ctx, &out,
		[]string{urls[0], "http://127.0.0.1:1", urls[1], urls[0] + "/"},
		root, "127.0.0.1:7001")
	for _, u := range urls {
		peers, err := discoverPeers(u, root)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(peers, []string{"127.0.0.1:7001"}) {
			t.Fatalf("tracker %s peers = %v", u, peers)
		}
		if !strings.Contains(out.String(), "announced to tracker "+u) {
			t.Fatalf("announce to %s not reported: %q", u, out.String())
		}
	}
	if !strings.Contains(out.String(), "127.0.0.1:1") {
		t.Fatalf("dead tracker not named: %q", out.String())
	}
	cancel()
	finish()
	for _, u := range urls {
		peers, err := discoverPeers(u, root)
		if err != nil {
			t.Fatal(err)
		}
		if len(peers) != 0 {
			t.Fatalf("tracker %s still lists %v after withdraw", u, peers)
		}
	}
}

// seed -tracker is repeatable: it announces to every tracker,
// a dead one does not block the rest, and stopping withdraws
// from all of them.
func TestSeedAnnouncesToEveryTracker(t *testing.T) {
	dir, src, man, _ := seedGoalFixture(t)
	m, err := manifest.Load(man)
	if err != nil {
		t.Fatal(err)
	}
	var urls []string
	for i := 0; i < 2; i++ {
		srv := httptest.NewServer(tracker.Handler(tracker.NewRegistry(0, 0)))
		t.Cleanup(srv.Close)
		urls = append(urls, srv.URL)
	}
	out := &syncBuffer{}
	done := runAsync([]string{"seed", "-addr", "127.0.0.1:0",
		"-tracker", urls[0], "-tracker", "http://127.0.0.1:1",
		"-tracker", urls[1] + "/", "-tracker", urls[0],
		"-seed-time", "1500ms",
		"-dir", filepath.Join(dir, "pieces"), man, src}, out)
	waitForOutput(t, out, "announced to tracker "+urls[1])
	for _, u := range urls {
		peers, err := discoverPeers(u, m.RootHash)
		if err != nil {
			t.Fatal(err)
		}
		if len(peers) != 1 {
			t.Fatalf("tracker %s peers = %v, want the seeder", u, peers)
		}
	}
	waitDone(t, done, out)
	if !strings.Contains(out.String(), "127.0.0.1:1") {
		t.Fatalf("dead tracker not named:\n%s", out.String())
	}
	for _, u := range urls {
		peers, err := discoverPeers(u, m.RootHash)
		if err != nil {
			t.Fatal(err)
		}
		if len(peers) != 0 {
			t.Fatalf("tracker %s still lists %v after seed stopped", u, peers)
		}
	}
}

func TestSeedRejectsBadTrackerFast(t *testing.T) {
	dir, src, man, _ := seedGoalFixture(t)
	var out bytes.Buffer
	err := run([]string{"seed", "-tracker", "127.0.0.1:6969",
		"-dir", filepath.Join(dir, "pieces"), man, src}, &out)
	if err == nil || !strings.Contains(err.Error(), "-tracker") {
		t.Fatalf("seed with bad tracker: err = %v", err)
	}
}

// get -tracker is repeatable and asks them all: the seeder is
// only on the last tracker, the first is dead, the middle is
// empty — the download still finds its peer.
func TestGetAsksEveryTracker(t *testing.T) {
	dir, _, man, data := seedGoalFixture(t)
	m, err := manifest.Load(man)
	if err != nil {
		t.Fatal(err)
	}
	seedStore, err := store.Open(filepath.Join(dir, "seed-pieces"), m)
	if err != nil {
		t.Fatal(err)
	}
	if err := seedStore.ImportFile(filepath.Join(dir, "hello.txt")); err != nil {
		t.Fatal(err)
	}
	seeder, err := swarm.New(m, seedStore)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = seeder.Serve(ctx, ln) }()

	empty := httptest.NewServer(tracker.Handler(tracker.NewRegistry(0, 0)))
	defer empty.Close()
	live := announceTo(t, m.RootHash, ln.Addr().String())

	dest := filepath.Join(dir, "downloaded.txt")
	var out bytes.Buffer
	if err := run([]string{"get",
		"-tracker", "http://127.0.0.1:1",
		"-tracker", empty.URL,
		"-tracker", live,
		"-dir", filepath.Join(dir, "get-pieces"), "-o", dest, man}, &out); err != nil {
		t.Fatalf("get via trackers: %v (output %q)", err, out.String())
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("downloaded file differs: %v", err)
	}
	if !strings.Contains(out.String(), "tracker returned 1 peer(s)") {
		t.Fatalf("get output %q", out.String())
	}
	if !strings.Contains(out.String(), "continuing with the others") {
		t.Fatalf("dead tracker not reported: %q", out.String())
	}
}

func TestGetRejectsBadTrackerFast(t *testing.T) {
	_, _, man, _ := seedGoalFixture(t)
	var out bytes.Buffer
	err := run([]string{"get", "-tracker", "ftp://example.com", man}, &out)
	if err == nil || !strings.Contains(err.Error(), "-tracker") {
		t.Fatalf("get with bad tracker: err = %v", err)
	}
}
