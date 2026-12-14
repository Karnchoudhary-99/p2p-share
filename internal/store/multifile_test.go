package store

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
)

func multiFixture(t *testing.T) (string, *manifest.Manifest, map[string][]byte) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "album")
	files := map[string][]byte{
		"a.txt":     bytes.Repeat([]byte("a"), 10),
		"sub/b.txt": bytes.Repeat([]byte("b"), 10),
		"empty.txt": {},
		"c.bin":     {9, 8, 7, 6, 5},
	}
	for rel, data := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m, err := manifest.BuildDir(root, 16)
	if err != nil {
		t.Fatal(err)
	}
	return root, m, files
}

func TestImportAndAssembleMultiFileTree(t *testing.T) {
	root, m, files := multiFixture(t)
	st, err := Open(filepath.Join(t.TempDir(), "pieces"), m)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ImportPath(root); err != nil {
		t.Fatal(err)
	}
	if !st.Complete() {
		t.Fatalf("held %d/%d", st.Count(), len(m.Pieces))
	}
	out := filepath.Join(t.TempDir(), "downloaded")
	if err := st.Assemble(out); err != nil {
		t.Fatal(err)
	}
	for rel, want := range files {
		got, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(rel)))
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s: got %q err %v", rel, got, err)
		}
	}
	// Assembling onto an existing file path must fail, not clobber.
	file := filepath.Join(t.TempDir(), "afile")
	os.WriteFile(file, []byte("x"), 0o644)
	if err := st.Assemble(file); err == nil {
		t.Fatal("assemble onto a file succeeded")
	}
}

func TestImportPathRejectsMismatchedTree(t *testing.T) {
	root, m, _ := multiFixture(t)
	st, _ := Open(filepath.Join(t.TempDir(), "pieces"), m)
	// Corrupt one byte, same size: piece verification must catch it.
	p := filepath.Join(root, "sub", "b.txt")
	raw, _ := os.ReadFile(p)
	raw[0] ^= 0xff
	os.WriteFile(p, raw, 0o644)
	if err := st.ImportPath(root); err == nil {
		t.Fatal("corrupt tree imported")
	}
	// Missing file.
	os.Remove(p)
	if err := st.ImportPath(root); err == nil {
		t.Fatal("tree with missing file imported")
	}
	// A plain file where a tree is expected.
	if err := st.ImportPath(filepath.Join(root, "a.txt")); err == nil {
		t.Fatal("single file imported as tree")
	}
}

func TestAssembleMultiRequiresComplete(t *testing.T) {
	_, m, _ := multiFixture(t)
	st, _ := Open(filepath.Join(t.TempDir(), "pieces"), m)
	if err := st.Assemble(filepath.Join(t.TempDir(), "out")); err == nil {
		t.Fatal("incomplete store assembled")
	}
}
