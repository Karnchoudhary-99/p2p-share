package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/magnet"
)

// webSeedFixture writes a file + manifest and serves the file over
// HTTP with Range support, as any static host would.
func webSeedFixture(t *testing.T) (dir, man string, data []byte, seedURL string) {
	t.Helper()
	dir = t.TempDir()
	data = bytes.Repeat([]byte("web-seed-data!"), 300) // 4200 bytes
	src := filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatal(err)
	}
	man = filepath.Join(dir, "hello.manifest.json")
	var out bytes.Buffer
	if err := run([]string{"manifest", "-piece-size", "256", "-o", man, src}, &out); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "hello.txt", time.Time{}, bytes.NewReader(data))
	}))
	t.Cleanup(srv.Close)
	return dir, man, data, srv.URL + "/hello.txt"
}

// No peers at all: a web seed alone completes the download.
func TestGetFromWebSeedOnly(t *testing.T) {
	dir, man, data, seedURL := webSeedFixture(t)
	dest := filepath.Join(dir, "copy.txt")
	var out bytes.Buffer
	err := run([]string{"get", "-webseed", seedURL,
		"-dir", filepath.Join(dir, "pieces"), "-o", dest, man}, &out)
	if err != nil {
		t.Fatalf("get -webseed: %v (output %q)", err, out.String())
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("downloaded file differs (err %v)", err)
	}
	if !strings.Contains(out.String(), "1 web seed(s)") ||
		!strings.Contains(out.String(), "web seeds:") {
		t.Fatalf("output does not report the web seed: %q", out.String())
	}
}

// magnet -webseed embeds a ws hint that parses back.
func TestMagnetCommandEmbedsWebSeed(t *testing.T) {
	_, man, _, seedURL := webSeedFixture(t)
	var out bytes.Buffer
	if err := run([]string{"magnet", "-webseed", seedURL, man}, &out); err != nil {
		t.Fatal(err)
	}
	link, err := magnet.Parse(strings.TrimSpace(out.String()))
	if err != nil {
		t.Fatal(err)
	}
	if len(link.WebSeeds) != 1 || link.WebSeeds[0] != seedURL {
		t.Fatalf("link web seeds = %v, want [%s]", link.WebSeeds, seedURL)
	}
}

// A magnet carrying both a peer hint (for metadata) and a ws hint
// downloads fine; the seed is used for pieces.
func TestGetMagnetWithWebSeedHint(t *testing.T) {
	dir, man, data, seedURL := webSeedFixture(t)
	src := filepath.Join(dir, "hello.txt")
	_, addr, cancel := startSeeder(t, dir, src, man)
	defer cancel()

	var out bytes.Buffer
	if err := run([]string{"magnet", "-peer", addr, "-webseed", seedURL, man}, &out); err != nil {
		t.Fatal(err)
	}
	link := strings.TrimSpace(out.String())
	dest := filepath.Join(dir, "copy.txt")
	out.Reset()
	err := run([]string{"get", "-dir", filepath.Join(dir, "pieces"), "-o", dest, link}, &out)
	if err != nil {
		t.Fatalf("get magnet+ws: %v (output %q)", err, out.String())
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("downloaded file differs (err %v)", err)
	}
}

func TestGetRejectsBadWebSeed(t *testing.T) {
	dir, man, _, _ := webSeedFixture(t)
	var out bytes.Buffer
	err := run([]string{"get", "-webseed", "ftp://example.com/hello.txt",
		"-dir", filepath.Join(dir, "pieces"), man}, &out)
	if err == nil || !strings.Contains(err.Error(), "scheme") {
		t.Fatalf("err = %v, want scheme validation error", err)
	}
}
