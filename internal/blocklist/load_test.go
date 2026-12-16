package blocklist

import (
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "blocked.txt")
	if err := os.WriteFile(path, []byte("# comment\n203.0.113.0/24\n!203.0.113.9\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	l, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !l.Contains(netip.MustParseAddr("203.0.113.7")) || l.Contains(netip.MustParseAddr("203.0.113.9")) {
		t.Fatal("loaded list does not match its file")
	}

	if _, err := LoadFile(filepath.Join(dir, "missing.txt")); err == nil ||
		!strings.Contains(err.Error(), "missing.txt") {
		t.Fatalf("missing file err = %v, want it to name the path", err)
	}

	bad := filepath.Join(dir, "bad.txt")
	if err := os.WriteFile(bad, []byte("bogus\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(bad); err == nil || !strings.Contains(err.Error(), "bad.txt") ||
		!strings.Contains(err.Error(), "line 1") {
		t.Fatalf("bad file err = %v, want path and line", err)
	}
}
