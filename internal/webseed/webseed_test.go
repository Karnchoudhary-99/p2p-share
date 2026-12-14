package webseed

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
)

// testManifest builds a manifest over content with small pieces so
// tests exercise several ranges, including a short last piece.
func testManifest(t *testing.T, content []byte) *manifest.Manifest {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file.bin")
	if err := os.WriteFile(path, content, 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Build(path, 16)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func content() []byte {
	// 50 bytes: pieces of 16, 16, 16, 2.
	return []byte("0123456789abcdef0123456789abcdef0123456789abcdef12")
}

func TestFetchPieceRange(t *testing.T) {
	data := content()
	m := testManifest(t, data)
	var sawRange string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawRange = r.Header.Get("Range")
		http.ServeContent(w, r, "file.bin", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()

	c, err := New(srv.URL+"/file.bin", m)
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range m.Pieces {
		got, err := c.FetchPiece(context.Background(), i)
		if err != nil {
			t.Fatalf("piece %d: %v", i, err)
		}
		if !bytes.Equal(got, data[p.Offset:p.Offset+p.Length]) {
			t.Fatalf("piece %d = %q, want %q", i, got, data[p.Offset:p.Offset+p.Length])
		}
	}
	if sawRange != "bytes=48-49" {
		t.Fatalf("last Range header = %q, want bytes=48-49", sawRange)
	}
}

// A server that ignores Range and returns the whole stream with 200
// (python -m http.server does this) must still work.
func TestFetchPieceRangeIgnored(t *testing.T) {
	data := content()
	m := testManifest(t, data)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", fmt.Sprint(len(data)))
		_, _ = w.Write(data)
	}))
	defer srv.Close()

	c, err := New(srv.URL, m)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.FetchPiece(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data[32:48]) {
		t.Fatalf("piece 2 = %q, want %q", got, data[32:48])
	}
}

func TestFetchPieceRejectsWrongContent(t *testing.T) {
	data := content()
	m := testManifest(t, data)
	other := bytes.Repeat([]byte("x"), len(data))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "file.bin", time.Time{}, bytes.NewReader(other))
	}))
	defer srv.Close()

	c, _ := New(srv.URL, m)
	if _, err := c.FetchPiece(context.Background(), 0); err == nil ||
		!strings.Contains(err.Error(), "hash mismatch") {
		t.Fatalf("err = %v, want hash mismatch", err)
	}
}

func TestFetchPieceRejectsBadContentRange(t *testing.T) {
	data := content()
	m := testManifest(t, data)
	cases := map[string]string{
		"wrong range":  "bytes 0-15/50",
		"wrong total":  "bytes 16-31/999",
		"garbage":      "bananas",
		"missing unit": "16-31/50",
	}
	for name, header := range cases {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Range", header)
				w.WriteHeader(http.StatusPartialContent)
				_, _ = w.Write(data[16:32])
			}))
			defer srv.Close()
			c, _ := New(srv.URL, m)
			if _, err := c.FetchPiece(context.Background(), 1); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestFetchPieceHTTPErrorAndShortBody(t *testing.T) {
	data := content()
	m := testManifest(t, data)

	notFound := httptest.NewServer(http.NotFoundHandler())
	defer notFound.Close()
	c, _ := New(notFound.URL, m)
	if _, err := c.FetchPiece(context.Background(), 0); err == nil ||
		!strings.Contains(err.Error(), "404") {
		t.Fatalf("err = %v, want HTTP 404", err)
	}

	short := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Range", "bytes 0-15/50")
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(data[:5])
	}))
	defer short.Close()
	c, _ = New(short.URL, m)
	if _, err := c.FetchPiece(context.Background(), 0); err == nil {
		t.Fatal("short body: expected error")
	}

	// 200 with a declared length that is not the stream size: the
	// URL hosts something else entirely.
	wrongSize := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "7")
		_, _ = w.Write([]byte("1234567"))
	}))
	defer wrongSize.Close()
	c, _ = New(wrongSize.URL, m)
	if _, err := c.FetchPiece(context.Background(), 0); err == nil ||
		!strings.Contains(err.Error(), "ignored Range") {
		t.Fatalf("err = %v, want ignored-Range size error", err)
	}
}

func TestFetchPieceTimeoutAndRangeCheck(t *testing.T) {
	m := testManifest(t, content())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()

	c, _ := New(srv.URL, m, WithTimeout(50*time.Millisecond))
	start := time.Now()
	if _, err := c.FetchPiece(context.Background(), 0); err == nil {
		t.Fatal("expected timeout error")
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("timeout took %v", elapsed)
	}
	if _, err := c.FetchPiece(context.Background(), len(m.Pieces)); err == nil {
		t.Fatal("out-of-range piece: expected error")
	}
	if _, err := c.FetchPiece(context.Background(), -1); err == nil {
		t.Fatal("negative piece: expected error")
	}
}

func TestNewValidatesURL(t *testing.T) {
	m := testManifest(t, content())
	bad := []string{
		"",
		"file.bin",
		"ftp://example.com/file.bin",
		"file:///etc/passwd",
		"https://user:pass@example.com/file.bin",
		"https://example.com/file.bin#fragment",
		"https:///file.bin",
	}
	for _, raw := range bad {
		if _, err := New(raw, m); err == nil {
			t.Errorf("New(%q): expected error", raw)
		}
	}
	for _, raw := range []string{
		"http://127.0.0.1:8000/file.bin",
		"https://cdn.example.com/a/b.bin?token=abc",
	} {
		c, err := New(raw, m)
		if err != nil {
			t.Errorf("New(%q): %v", raw, err)
		} else if c.URL() != raw {
			t.Errorf("URL() = %q, want %q", c.URL(), raw)
		}
	}
	if _, err := New("https://example.com/f", nil); err == nil {
		t.Error("nil manifest: expected error")
	}
}

// Redirects to the real file (CDN style) work; a redirect loop stops.
func TestFetchPieceRedirects(t *testing.T) {
	data := content()
	m := testManifest(t, data)
	mux := http.NewServeMux()
	mux.HandleFunc("/old", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/file.bin", http.StatusFound)
	})
	mux.HandleFunc("/loop", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/loop", http.StatusFound)
	})
	mux.HandleFunc("/file.bin", func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "file.bin", time.Time{}, bytes.NewReader(data))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	c, _ := New(srv.URL+"/old", m)
	got, err := c.FetchPiece(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data[16:32]) {
		t.Fatalf("piece 1 = %q", got)
	}

	c, _ = New(srv.URL+"/loop", m)
	if _, err := c.FetchPiece(context.Background(), 0); err == nil ||
		!strings.Contains(err.Error(), "redirect") {
		t.Fatalf("err = %v, want redirect error", err)
	}
}
