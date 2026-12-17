package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
	"github.com/Karnchoudhary-99/p2p-share/internal/store"
)

// get must refuse to overwrite an existing output whose contents
// differ from the manifest — before downloading anything — while
// an identical output re-runs cleanly and -force replaces
// explicitly. See docs/safe-output.md.
func TestGetRefusesToOverwriteDifferingOutput(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("safe output!"), 100)
	src := filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatal(err)
	}
	man := filepath.Join(dir, "hello.manifest.json")
	var out bytes.Buffer
	if err := run([]string{"manifest", "-piece-size", "128", "-o", man, src}, &out); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "downloaded.txt")
	sentinel := []byte("an older copy the user still wants")
	if err := os.WriteFile(dest, sentinel, 0o644); err != nil {
		t.Fatal(err)
	}

	// Empty store, no peers: the refusal must come first, proving
	// the check runs before discovery/download, not after.
	emptyDir := filepath.Join(dir, "empty-pieces")
	out.Reset()
	err := run([]string{"get", "-dir", emptyDir, "-o", dest, man}, &out)
	if err == nil || !strings.Contains(err.Error(), "refusing to overwrite") {
		t.Fatalf("get over differing output: err %v output %q", err, out.String())
	}
	if !strings.Contains(err.Error(), "-force") {
		t.Fatalf("refusal does not name the override: %v", err)
	}
	got, _ := os.ReadFile(dest)
	if !bytes.Equal(got, sentinel) {
		t.Fatalf("refused get damaged the output: %q", got)
	}

	// Fill the store so get needs no peer.
	m, err := manifest.Load(man)
	if err != nil {
		t.Fatal(err)
	}
	getDir := filepath.Join(dir, "get-pieces")
	st, err := store.Open(getDir, m)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ImportFile(src); err != nil {
		t.Fatal(err)
	}

	// Still refused with a complete store.
	out.Reset()
	if err := run([]string{"get", "-dir", getDir, "-o", dest, man}, &out); err == nil {
		t.Fatal("get overwrote differing output without -force")
	}
	got, _ = os.ReadFile(dest)
	if !bytes.Equal(got, sentinel) {
		t.Fatalf("refused get damaged the output: %q", got)
	}

	// -force replaces it, and says so.
	out.Reset()
	if err := run([]string{"get", "-force", "-dir", getDir, "-o", dest, man}, &out); err != nil {
		t.Fatalf("get -force: %v (output %q)", err, out.String())
	}
	if !strings.Contains(out.String(), "-force: replacing") {
		t.Fatalf("forced get did not report the replacement: %q", out.String())
	}
	got, _ = os.ReadFile(dest)
	if !bytes.Equal(got, data) {
		t.Fatal("forced get did not write the manifest content")
	}

	// Re-running over the now-identical output needs no -force.
	out.Reset()
	if err := run([]string{"get", "-dir", getDir, "-o", dest, man}, &out); err != nil {
		t.Fatalf("re-run over identical output: %v (output %q)", err, out.String())
	}
}
