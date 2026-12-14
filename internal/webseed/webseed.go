// Package webseed fetches pieces from a plain HTTP(S) server that
// hosts the shared content — the BitTorrent "web seed" idea. The URL
// names the logical piece stream: for a single-file manifest that is
// just the file itself, for a multi-file manifest it is the
// concatenation of the files in manifest order (the same stream the
// pieces were cut from).
//
// A web seed is exactly as untrusted as a peer. Every byte range it
// returns is checked against the manifest's per-piece SHA-256 before
// it is handed back, so a wrong, stale or hostile server can waste
// bandwidth but can never corrupt a download.
package webseed

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
)

// DefaultTimeout bounds one piece request, headers and body
// together. Pieces default to 256 KiB, so a minute is generous even
// on a slow link; the point is that a hung server cannot hold a
// download worker forever.
const DefaultTimeout = 60 * time.Second

// maxRedirects caps redirect chains. Static hosting and CDNs use one
// or two; an endless chain is a misconfiguration or a loop.
const maxRedirects = 5

// Client is one web-seed URL bound to one manifest. It is safe for
// concurrent use: piece fetches share only the HTTP client and the
// immutable manifest.
type Client struct {
	url     string
	m       *manifest.Manifest
	http    *http.Client
	timeout time.Duration
}

// Option tunes a Client.
type Option func(*Client)

// WithHTTPClient replaces the HTTP client (tests, custom transports,
// proxies). Redirect policy and timeout are then the caller's; the
// per-request context deadline still applies.
func WithHTTPClient(h *http.Client) Option {
	return func(c *Client) { c.http = h }
}

// WithTimeout sets the per-piece request deadline. Non-positive means
// DefaultTimeout.
func WithTimeout(d time.Duration) Option {
	return func(c *Client) {
		if d > 0 {
			c.timeout = d
		}
	}
}

// New validates rawURL as a web seed for m. The URL must be absolute
// http or https with a host; embedded credentials are rejected (a
// seed URL gets pasted into magnet links and shell history, so it
// must never carry a secret) and so are fragments (meaningless to a
// server, so their presence means the URL was copied wrong).
func New(rawURL string, m *manifest.Manifest, opts ...Option) (*Client, error) {
	if m == nil {
		return nil, errors.New("web seed: nil manifest")
	}
	if err := m.Validate(); err != nil {
		return nil, fmt.Errorf("web seed: %w", err)
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("web seed %q: %w", rawURL, err)
	}
	switch {
	case u.Scheme != "http" && u.Scheme != "https":
		return nil, fmt.Errorf("web seed %q: scheme must be http or https", rawURL)
	case u.Host == "":
		return nil, fmt.Errorf("web seed %q: missing host", rawURL)
	case u.User != nil:
		return nil, fmt.Errorf("web seed %q: credentials in the URL are not allowed", rawURL)
	case u.Fragment != "":
		return nil, fmt.Errorf("web seed %q: fragments are not allowed", rawURL)
	}
	c := &Client{url: u.String(), m: m, timeout: DefaultTimeout}
	for _, opt := range opts {
		opt(c)
	}
	if c.http == nil {
		c.http = &http.Client{
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= maxRedirects {
					return fmt.Errorf("stopped after %d redirects", maxRedirects)
				}
				// A redirect must not smuggle the fetch onto a
				// different scheme family or carry credentials.
				if req.URL.Scheme != "http" && req.URL.Scheme != "https" {
					return fmt.Errorf("redirect to non-http scheme %q", req.URL.Scheme)
				}
				if req.URL.User != nil {
					return errors.New("redirect to a URL with credentials")
				}
				return nil
			},
		}
	}
	return c, nil
}

// URL is the validated seed URL.
func (c *Client) URL() string { return c.url }

// FetchPiece returns piece index's bytes from the seed, verified
// against the manifest hash. It asks for exactly the piece's byte
// range; a server that ignores Range and answers 200 with the whole
// stream is tolerated by discarding the bytes before the piece
// (bounded by the manifest size), because plenty of plain static
// servers do exactly that. Anything else — a wrong Content-Range, a
// short or overlong body, a hash mismatch — is an error and no bytes
// are returned.
func (c *Client) FetchPiece(ctx context.Context, index int) ([]byte, error) {
	if index < 0 || index >= len(c.m.Pieces) {
		return nil, fmt.Errorf("web seed %s: piece %d out of range (manifest has %d pieces)",
			c.url, index, len(c.m.Pieces))
	}
	p := c.m.Pieces[index]
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return nil, fmt.Errorf("web seed %s: %w", c.url, err)
	}
	// Range is inclusive at both ends; a zero-length piece cannot
	// exist (manifest validation), so end >= start always.
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", p.Offset, p.Offset+p.Length-1))
	req.Header.Set("User-Agent", "p2p-share (web seed)")

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("web seed %s: piece %d: %w", c.url, index, err)
	}
	defer resp.Body.Close()

	var data []byte
	switch resp.StatusCode {
	case http.StatusPartialContent:
		if err := checkContentRange(resp.Header.Get("Content-Range"), p, c.m.Size); err != nil {
			return nil, fmt.Errorf("web seed %s: piece %d: %w", c.url, index, err)
		}
		data, err = readExact(resp.Body, p.Length)
	case http.StatusOK:
		// Range ignored: the body should be the whole stream. A
		// declared length that disagrees with the manifest means
		// this URL hosts something else — fail before reading.
		if resp.ContentLength >= 0 && resp.ContentLength != c.m.Size {
			return nil, fmt.Errorf("web seed %s: piece %d: server ignored Range and reports %d bytes, manifest stream is %d",
				c.url, index, resp.ContentLength, c.m.Size)
		}
		data, err = readRangeFromFull(resp.Body, p.Offset, p.Length)
	default:
		// Drain a little so the connection can be reused; the body
		// of an error page is not worth reading whole.
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("web seed %s: piece %d: HTTP %s", c.url, index, resp.Status)
	}
	if err != nil {
		return nil, fmt.Errorf("web seed %s: piece %d: %w", c.url, index, err)
	}
	if !c.m.VerifyPiece(index, data) {
		return nil, fmt.Errorf("web seed %s: piece %d: hash mismatch (server is not hosting this content)",
			c.url, index)
	}
	return data, nil
}

// checkContentRange verifies a 206 response really carries the byte
// range that was asked for, from a stream of the manifest's size. A
// server answering a different range (or a different total) is
// hosting different content; the piece hash would catch it anyway,
// but failing here says why.
func checkContentRange(header string, p manifest.Piece, size int64) error {
	// Form: bytes <start>-<end>/<total>, total may be "*".
	rest, ok := strings.CutPrefix(header, "bytes ")
	if !ok {
		return fmt.Errorf("bad Content-Range %q", header)
	}
	rangePart, totalPart, ok := strings.Cut(rest, "/")
	if !ok {
		return fmt.Errorf("bad Content-Range %q", header)
	}
	startStr, endStr, ok := strings.Cut(rangePart, "-")
	if !ok {
		return fmt.Errorf("bad Content-Range %q", header)
	}
	start, err1 := strconv.ParseInt(startStr, 10, 64)
	end, err2 := strconv.ParseInt(endStr, 10, 64)
	if err1 != nil || err2 != nil {
		return fmt.Errorf("bad Content-Range %q", header)
	}
	if start != p.Offset || end != p.Offset+p.Length-1 {
		return fmt.Errorf("Content-Range %q does not match requested piece range %d-%d",
			header, p.Offset, p.Offset+p.Length-1)
	}
	if totalPart != "*" {
		total, err := strconv.ParseInt(totalPart, 10, 64)
		if err != nil {
			return fmt.Errorf("bad Content-Range %q", header)
		}
		if total != size {
			return fmt.Errorf("Content-Range total %d does not match manifest stream size %d", total, size)
		}
	}
	return nil
}

// readExact reads exactly n bytes and rejects a body with more: an
// overlong 206 body means the server is not honouring the range it
// claimed to.
func readExact(r io.Reader, n int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, n+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != n {
		return nil, fmt.Errorf("body is %d bytes, piece is %d", len(data), n)
	}
	return data, nil
}

// readRangeFromFull extracts [offset, offset+length) from a full
// stream body, discarding the prefix. The discard is bounded by the
// offset itself, so a hostile server cannot make us read unboundedly
// before the piece starts; after the piece we stop reading and close
// (the hash decides whether what we got was right).
func readRangeFromFull(r io.Reader, offset, length int64) ([]byte, error) {
	if _, err := io.CopyN(io.Discard, r, offset); err != nil {
		return nil, fmt.Errorf("stream ended before piece offset %d: %w", offset, err)
	}
	data := make([]byte, length)
	if _, err := io.ReadFull(r, data); err != nil {
		return nil, fmt.Errorf("stream ended inside piece: %w", err)
	}
	return data, nil
}
