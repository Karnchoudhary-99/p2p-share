// Package magnet encodes and parses p2p-share magnet links: a single
// URI that names a swarm by its manifest root hash, optionally with a
// display name, tracker URLs, direct peer addresses and web-seed
// URLs, so a leecher
// needs no manifest file out of band — it fetches the manifest itself
// from a peer (see swarm.FetchManifest) and verifies it against the
// root hash in the link before trusting a single piece hash in it.
//
// The layout follows the BitTorrent magnet convention:
//
//	magnet:?xt=urn:p2p-share:<root-hash-hex>&dn=<name>&tr=<tracker>&x.pe=<peer>&ws=<web-seed>&x.pk=<signer-key>
//
// Only xt is required. dn is a display hint, never a path to write to
// without sanitising. tr, x.pe and ws (the BitTorrent web-seed
// parameter) may repeat. Unknown parameters are
// ignored on parse (other tools may add their own), but everything
// this package acts on is validated strictly: a magnet link is
// untrusted input, typically pasted from somewhere else.
package magnet

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
)

// Scheme and URN prefix identifying a p2p-share magnet link.
const (
	Scheme    = "magnet"
	URNPrefix = "urn:p2p-share:"
)

// Bounds on untrusted links: enough for any real swarm, small enough
// that a pasted link cannot make the client dial or query forever.
const (
	MaxTrackers = 16
	MaxPeers    = 64
	MaxWebSeeds = 16
	MaxNameLen  = 256
)

// Link is one parsed magnet URI.
type Link struct {
	// RootHash is the manifest root hash, 64 lowercase hex chars.
	RootHash string
	// Name is the optional display name (dn). A hint only.
	Name string
	// Trackers are optional tracker base URLs (tr), in link order.
	Trackers []string
	// Peers are optional direct peer addresses (x.pe), host:port.
	Peers []string
	// WebSeeds are optional http(s) URLs (ws) hosting the piece
	// stream, fetched by range request and hash-verified like any
	// peer piece. Note a web seed cannot serve the manifest
	// itself, so a magnet still needs a peer, tracker or DHT node
	// for metadata unless the manifest is already cached.
	WebSeeds []string
	// TrustedKey is the optional publisher public key (x.pk),
	// 64 lowercase hex chars. When present, the leecher must
	// require the fetched/cached manifest to be signed by this
	// key: the link then pins not just the content (xt) but who
	// released it, so a peer cannot substitute a manifest for
	// other content signed by someone else. A link built from a
	// signed manifest carries its signer automatically.
	TrustedKey string
}

// IsMagnet reports whether s looks like a magnet URI at all, so the
// CLI can tell a link apart from a manifest file path.
func IsMagnet(s string) bool {
	return strings.HasPrefix(strings.ToLower(s), Scheme+":?")
}

// FromManifest builds the link for a manifest, with optional tracker
// and peer hints. The manifest is validated first: a link must never
// advertise a root hash the manifest itself does not match.
func FromManifest(m *manifest.Manifest, trackers, peers []string) (*Link, error) {
	return FromManifestWithHints(m, trackers, peers, nil)
}

// FromManifestWithHints is FromManifest plus web-seed hints.
func FromManifestWithHints(m *manifest.Manifest, trackers, peers, webSeeds []string) (*Link, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	l := &Link{RootHash: m.RootHash, Name: m.Name, Trackers: trackers, Peers: peers, WebSeeds: webSeeds,
		TrustedKey: m.SignerPublicKey()}
	if err := l.validate(); err != nil {
		return nil, err
	}
	return l, nil
}

// String renders the canonical URI: xt first, then dn, trackers and
// peers in order, all values query-escaped.
func (l *Link) String() string {
	q := url.Values{}
	q.Set("xt", URNPrefix+l.RootHash)
	if l.Name != "" {
		q.Set("dn", l.Name)
	}
	for _, tr := range l.Trackers {
		q.Add("tr", tr)
	}
	for _, pe := range l.Peers {
		q.Add("x.pe", pe)
	}
	for _, ws := range l.WebSeeds {
		q.Add("ws", ws)
	}
	if l.TrustedKey != "" {
		q.Set("x.pk", l.TrustedKey)
	}
	// url.Values.Encode sorts keys; magnet readers do not care, and
	// a stable rendering keeps links diffable and testable.
	return Scheme + ":?" + q.Encode()
}

// Parse validates and decodes a magnet URI. Duplicate trackers/peers
// are deduplicated, first occurrence wins. Unknown parameters are
// ignored; a missing or malformed xt, tracker or peer is an error —
// silently dropping a hint the user pasted would surface later as a
// mysteriously unreachable swarm.
func Parse(s string) (*Link, error) {
	if !IsMagnet(s) {
		return nil, errors.New("not a magnet link")
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, fmt.Errorf("parse magnet link: %w", err)
	}
	q := u.Query()
	xts := q["xt"]
	if len(xts) != 1 {
		return nil, fmt.Errorf("magnet link must carry exactly one xt parameter, got %d", len(xts))
	}
	root, ok := strings.CutPrefix(xts[0], URNPrefix)
	if !ok {
		return nil, fmt.Errorf("xt %q is not a %s URN", xts[0], URNPrefix)
	}
	if pks := q["x.pk"]; len(pks) > 1 {
		return nil, fmt.Errorf("magnet link must carry at most one x.pk parameter, got %d", len(pks))
	}
	l := &Link{
		RootHash:   strings.ToLower(root),
		Name:       q.Get("dn"),
		Trackers:   dedupe(q["tr"]),
		Peers:      dedupe(q["x.pe"]),
		WebSeeds:   dedupe(q["ws"]),
		TrustedKey: strings.ToLower(q.Get("x.pk")),
	}
	if err := l.validate(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *Link) validate() error {
	if !validRootHash(l.RootHash) {
		return fmt.Errorf("root hash %q is not 64 hex characters", l.RootHash)
	}
	if len(l.Name) > MaxNameLen {
		return fmt.Errorf("display name is %d bytes, max %d", len(l.Name), MaxNameLen)
	}
	if strings.ContainsAny(l.Name, "\x00\r\n") {
		return errors.New("display name contains control characters")
	}
	if len(l.Trackers) > MaxTrackers {
		return fmt.Errorf("%d trackers, max %d", len(l.Trackers), MaxTrackers)
	}
	for _, tr := range l.Trackers {
		if err := validTracker(tr); err != nil {
			return err
		}
	}
	if len(l.Peers) > MaxPeers {
		return fmt.Errorf("%d peers, max %d", len(l.Peers), MaxPeers)
	}
	for _, pe := range l.Peers {
		if err := validPeer(pe); err != nil {
			return err
		}
	}
	if len(l.WebSeeds) > MaxWebSeeds {
		return fmt.Errorf("%d web seeds, max %d", len(l.WebSeeds), MaxWebSeeds)
	}
	for _, ws := range l.WebSeeds {
		if err := validWebSeed(ws); err != nil {
			return err
		}
	}
	if l.TrustedKey != "" && !validRootHash(l.TrustedKey) {
		// Same shape as a root hash: 32 bytes, hex-encoded. A
		// malformed trust pin must fail loudly, never be dropped
		// into an unpinned download.
		return fmt.Errorf("trusted key %q is not 64 hex characters", l.TrustedKey)
	}
	return nil
}

// validWebSeed mirrors webseed.New's URL rules without importing it
// (the magnet package stays a leaf): http(s), a host, no credentials
// (a pasted link must never carry a secret), no fragment.
func validWebSeed(s string) error {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("web seed %q is not an http(s) URL", s)
	}
	if u.User != nil {
		return fmt.Errorf("web seed %q must not carry credentials", s)
	}
	if u.Fragment != "" {
		return fmt.Errorf("web seed %q must not carry a fragment", s)
	}
	return nil
}

func validRootHash(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func validTracker(s string) error {
	u, err := url.Parse(s)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("tracker %q is not an http(s) URL", s)
	}
	if u.User != nil {
		// Credentials in a pasted link would be sent to the tracker;
		// trackers here are anonymous, so refuse rather than leak.
		return fmt.Errorf("tracker %q must not carry credentials", s)
	}
	return nil
}

func validPeer(s string) error {
	host, port, err := net.SplitHostPort(s)
	if err != nil || host == "" || strings.ContainsAny(host, " \t\r\n/") {
		return fmt.Errorf("peer %q is not host:port", s)
	}
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 {
		return fmt.Errorf("peer %q has an invalid port", s)
	}
	return nil
}

func dedupe(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	if len(out) == 0 {
		// All values were empty (e.g. a bare "&tr"): report no
		// hints as nil, same as an absent parameter, so a parsed
		// link equals its String -> Parse round trip.
		return nil
	}
	return out
}
