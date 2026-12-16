package magnet

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
)

const testRoot = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func TestParseRoundTrip(t *testing.T) {
	l := &Link{
		RootHash: testRoot,
		Name:     "album (2026) & friends",
		Trackers: []string{"http://127.0.0.1:6969", "https://tracker.example.com/announce"},
		Peers:    []string{"127.0.0.1:6881", "[::1]:6882"},
	}
	got, err := Parse(l.String())
	if err != nil {
		t.Fatal(err)
	}
	if got.RootHash != l.RootHash || got.Name != l.Name ||
		strings.Join(got.Trackers, ",") != strings.Join(l.Trackers, ",") ||
		strings.Join(got.Peers, ",") != strings.Join(l.Peers, ",") {
		t.Fatalf("round trip = %+v, want %+v", got, l)
	}
	if got.String() != l.String() {
		t.Fatalf("canonical form unstable:\n%s\n%s", got, l)
	}
}

func TestParseMinimalAndUnknownParams(t *testing.T) {
	l, err := Parse("magnet:?xt=urn:p2p-share:" + strings.ToUpper(testRoot) + "&kt=ignored&dn=")
	if err != nil {
		t.Fatal(err)
	}
	if l.RootHash != testRoot || l.Name != "" || l.Trackers != nil || l.Peers != nil {
		t.Fatalf("minimal link = %+v", l)
	}
}

func TestParseDedupesHints(t *testing.T) {
	l, err := Parse("magnet:?xt=urn:p2p-share:" + testRoot +
		"&tr=http%3A%2F%2F127.0.0.1%3A6969&tr=http%3A%2F%2F127.0.0.1%3A6969" +
		"&x.pe=127.0.0.1%3A6881&x.pe=127.0.0.1%3A6881")
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Trackers) != 1 || len(l.Peers) != 1 {
		t.Fatalf("hints not deduped: %+v", l)
	}
}

func TestParseRejectsBadLinks(t *testing.T) {
	bad := []string{
		"hello.manifest.json",
		"magnet:xt=urn:p2p-share:" + testRoot, // no ?
		"magnet:?dn=no-xt",
		"magnet:?xt=urn:btih:" + testRoot,                 // BitTorrent info-hash, not ours
		"magnet:?xt=urn:p2p-share:xyz",                    // short root
		"magnet:?xt=urn:p2p-share:" + testRoot[:63] + "g", // non-hex root
		"magnet:?xt=urn:p2p-share:" + testRoot + "&xt=urn:p2p-share:" + testRoot,
		"magnet:?xt=urn:p2p-share:" + testRoot + "&tr=ftp%3A%2F%2Fx",
		"magnet:?xt=urn:p2p-share:" + testRoot + "&tr=http%3A%2F%2Fuser%3Apass%40host",
		"magnet:?xt=urn:p2p-share:" + testRoot + "&x.pe=no-port",
		"magnet:?xt=urn:p2p-share:" + testRoot + "&x.pe=127.0.0.1%3A99999",
		"magnet:?xt=urn:p2p-share:" + testRoot + "&dn=" + strings.Repeat("a", MaxNameLen+1),
	}
	for _, s := range bad {
		if l, err := Parse(s); err == nil {
			t.Errorf("Parse(%q) = %+v, want error", s, l)
		}
	}
}

func TestFromManifest(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(src, []byte("hello magnet"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Build(src, 4)
	if err != nil {
		t.Fatal(err)
	}
	l, err := FromManifest(m, []string{"http://127.0.0.1:6969"}, []string{"127.0.0.1:6881"})
	if err != nil {
		t.Fatal(err)
	}
	if l.RootHash != m.RootHash || l.Name != "hello.txt" {
		t.Fatalf("link = %+v, manifest root %s", l, m.RootHash)
	}
	if _, err := Parse(l.String()); err != nil {
		t.Fatalf("own link does not parse: %v", err)
	}
	// A tampered manifest must not produce a link.
	m.RootHash = testRoot
	if _, err := FromManifest(m, nil, nil); err == nil {
		t.Fatal("tampered manifest produced a link")
	}
	// Bad hints are rejected at build time too.
	m2, _ := manifest.Build(src, 4)
	if _, err := FromManifest(m2, nil, []string{"no-port"}); err == nil {
		t.Fatal("bad peer hint accepted")
	}
}

func TestWebSeedHintsRoundTrip(t *testing.T) {
	l := &Link{RootHash: testRoot, WebSeeds: []string{
		"https://cdn.example.com/file.bin", "http://127.0.0.1:8000/file.bin"}}
	parsed, err := Parse(l.String())
	if err != nil {
		t.Fatal(err)
	}
	if len(parsed.WebSeeds) != 2 || parsed.WebSeeds[0] != "https://cdn.example.com/file.bin" {
		t.Fatalf("web seeds = %v", parsed.WebSeeds)
	}
	// Duplicates dedupe; hostile hints are rejected, not dropped.
	dup := "magnet:?xt=urn:p2p-share:" + testRoot +
		"&ws=https%3A%2F%2Fa.example%2Ff&ws=https%3A%2F%2Fa.example%2Ff"
	parsed, err = Parse(dup)
	if err != nil || len(parsed.WebSeeds) != 1 {
		t.Fatalf("dedupe: %v %v", parsed, err)
	}
	for _, bad := range []string{
		"ftp://example.com/f",
		"https://user:pass@example.com/f",
		"https://example.com/f#frag",
	} {
		link := "magnet:?xt=urn:p2p-share:" + testRoot + "&ws=" + url.QueryEscape(bad)
		if _, err := Parse(link); err == nil {
			t.Errorf("web seed %q: expected error", bad)
		}
	}
}

// A signed manifest's magnet link pins its signer (x.pk); an
// unsigned manifest's link carries no pin, and a malformed or
// duplicated pin is rejected rather than silently dropped into an
// unpinned download.
func TestTrustedKeyPin(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(path, []byte("signed hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Build(path, 64)
	if err != nil {
		t.Fatal(err)
	}
	link, err := FromManifest(m, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if link.TrustedKey != "" || strings.Contains(link.String(), "x.pk") {
		t.Fatalf("unsigned manifest link carries a pin: %s", link)
	}
	_, priv, err := manifest.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Sign(priv); err != nil {
		t.Fatal(err)
	}
	link, err = FromManifest(m, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if link.TrustedKey != m.SignerPublicKey() {
		t.Fatalf("TrustedKey = %s, want signer %s", link.TrustedKey, m.SignerPublicKey())
	}
	back, err := Parse(link.String())
	if err != nil {
		t.Fatal(err)
	}
	if back.TrustedKey != link.TrustedKey || back.String() != link.String() {
		t.Fatalf("pin round trip: %+v vs %s", back, link)
	}
	// Uppercase pin parses to lowercase, like the root hash.
	upper, err := Parse("magnet:?xt=urn:p2p-share:" + testRoot + "&x.pk=" + strings.ToUpper(testRoot))
	if err != nil || upper.TrustedKey != testRoot {
		t.Fatalf("uppercase pin: %+v, %v", upper, err)
	}
	for _, bad := range []string{
		"magnet:?xt=urn:p2p-share:" + testRoot + "&x.pk=xyz",
		"magnet:?xt=urn:p2p-share:" + testRoot + "&x.pk=" + testRoot[:32],
		"magnet:?xt=urn:p2p-share:" + testRoot + "&x.pk=" + testRoot + "&x.pk=" + testRoot,
	} {
		if _, err := Parse(bad); err == nil {
			t.Fatalf("bad pin accepted: %s", bad)
		}
	}
}
