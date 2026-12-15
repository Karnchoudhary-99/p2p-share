package swarm

import (
	"context"
	"testing"
	"time"
)

// throttledDownload runs one 640-byte, 10-piece download and returns
// how long it took. At a 320 B/s cap the burst (one second of rate,
// 320 bytes) covers half the file; the other half paces out over
// about a second — far above localhost transfer time, so the floor
// assertions below cannot pass by accident.
func throttledDownload(t *testing.T, configure func(seeder, leecher *Node)) (time.Duration, *Node, *Node) {
	t.Helper()
	data := fixtureData(640)
	m, src := fixtureManifest(t, data, 64)
	seeder := fixtureNode(t, m, src, nil)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })
	configure(seeder, leecher)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	start := time.Now()
	if err := leecher.Download(ctx, []string{serve(t, seeder)}, DownloadOptions{}); err != nil {
		t.Fatal(err)
	}
	assembleAndCheck(t, leecher, data)
	return time.Since(start), seeder, leecher
}

func TestUploadCapPacesSeeder(t *testing.T) {
	elapsed, seeder, _ := throttledDownload(t, func(seeder, _ *Node) {
		seeder.ConfigureBandwidth(320, 0)
	})
	if elapsed < 800*time.Millisecond {
		t.Fatalf("upload-capped download took %s, want ~1s of pacing", elapsed)
	}
	s := seeder.Stats()
	if s.UploadLimit != 320 || s.DownloadLimit != 0 {
		t.Fatalf("limits = %d/%d, want 320/0", s.UploadLimit, s.DownloadLimit)
	}
	if s.ThrottleWaits == 0 || s.ThrottleWait < 800*time.Millisecond {
		t.Fatalf("throttle stats = %d waits/%s, want paced waits", s.ThrottleWaits, s.ThrottleWait)
	}
}

func TestDownloadCapPacesLeecher(t *testing.T) {
	elapsed, _, leecher := throttledDownload(t, func(_, leecher *Node) {
		leecher.ConfigureBandwidth(0, 320)
	})
	if elapsed < 800*time.Millisecond {
		t.Fatalf("download-capped download took %s, want ~1s of pacing", elapsed)
	}
	s := leecher.Stats()
	if s.DownloadLimit != 320 || s.ThrottleWaits == 0 {
		t.Fatalf("download limit stats = %d, %d waits", s.DownloadLimit, s.ThrottleWaits)
	}
}

func TestWebSeedFetchesRespectDownloadCap(t *testing.T) {
	data := fixtureData(640)
	m, src := fixtureManifest(t, data, 64)
	leecher := fixtureNode(t, m, src, func(int) bool { return false })
	leecher.ConfigureBandwidth(0, 320)
	srv, _ := webSeedServer(t, data)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	start := time.Now()
	err := leecher.Download(ctx, nil, DownloadOptions{WebSeeds: []string{srv.URL + "/data.bin"}})
	if err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 800*time.Millisecond {
		t.Fatalf("web-seed download took %s, want ~1s of pacing", elapsed)
	}
	assembleAndCheck(t, leecher, data)
}

func TestBandwidthUnlimitedByDefaultAndClearable(t *testing.T) {
	data := fixtureData(128)
	m, src := fixtureManifest(t, data, 64)
	node := fixtureNode(t, m, src, nil)
	if s := node.Stats(); s.UploadLimit != 0 || s.DownloadLimit != 0 || s.ThrottleWaits != 0 {
		t.Fatalf("default stats = %+v, want unlimited", s)
	}
	node.ConfigureBandwidth(1000, 2000)
	if s := node.Stats(); s.UploadLimit != 1000 || s.DownloadLimit != 2000 {
		t.Fatalf("configured limits = %d/%d, want 1000/2000", s.UploadLimit, s.DownloadLimit)
	}
	node.ConfigureBandwidth(0, 0)
	if s := node.Stats(); s.UploadLimit != 0 || s.DownloadLimit != 0 {
		t.Fatalf("cleared limits = %d/%d, want 0/0", s.UploadLimit, s.DownloadLimit)
	}
}
