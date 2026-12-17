package store

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fillStore(t *testing.T, s *Store, data []byte) {
	t.Helper()
	for i := range s.Manifest().Pieces {
		if err := s.Put(i, piece(data, i)); err != nil {
			t.Fatal(err)
		}
	}
}

func tempLitter(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var litter []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".assemble-") {
			litter = append(litter, e.Name())
		}
	}
	return litter
}

// A piece corrupt on disk must fail assembly without truncating
// the file already sitting at the destination, and without
// leaving the temporary file behind.
func TestAssembleFailurePreservesExistingOutput(t *testing.T) {
	s, data := fixture(t)
	fillStore(t, s, data)
	// Corrupt piece 2 on disk, same length: presence says held,
	// the hash check during assembly says otherwise.
	if err := os.WriteFile(s.piecePath(2), bytes.Repeat([]byte("x"), 32), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "out.bin")
	sentinel := []byte("previous copy, do not lose me")
	if err := os.WriteFile(out, sentinel, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := s.Assemble(out); err == nil {
		t.Fatal("assembled from a corrupt piece")
	}
	got, err := os.ReadFile(out)
	if err != nil || !bytes.Equal(got, sentinel) {
		t.Fatalf("existing output damaged: %q err %v", got, err)
	}
	if litter := tempLitter(t, dir); len(litter) > 0 {
		t.Fatalf("temporary files left behind: %v", litter)
	}
}

// Successful assembly replaces the destination whole, keeps its
// permissions, creates missing parent directories, and leaves no
// temporary file.
func TestAssembleReplacesAtomically(t *testing.T) {
	s, data := fixture(t)
	fillStore(t, s, data)
	dir := t.TempDir()
	out := filepath.Join(dir, "nested", "out.bin")
	if err := s.Assemble(out); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(out)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("assembled %q err %v", got, err)
	}
	// Replace a private file: its 0600 must survive the rename,
	// not widen to the default.
	if err := os.Chmod(out, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Assemble(out); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(out)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %o after replace, want 600", info.Mode().Perm())
	}
	if litter := tempLitter(t, filepath.Dir(out)); len(litter) > 0 {
		t.Fatalf("temporary files left behind: %v", litter)
	}
}

// A symlink at the destination is replaced itself; assembly never
// writes through it into the target.
func TestAssembleReplacesSymlinkNotTarget(t *testing.T) {
	s, data := fixture(t)
	fillStore(t, s, data)
	dir := t.TempDir()
	target := filepath.Join(dir, "target.bin")
	sentinel := []byte("link target, untouched")
	if err := os.WriteFile(target, sentinel, 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out.bin")
	if err := os.Symlink(target, out); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := s.Assemble(out); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(target)
	if !bytes.Equal(got, sentinel) {
		t.Fatalf("symlink target overwritten: %q", got)
	}
	info, err := os.Lstat(out)
	if err != nil || !info.Mode().IsRegular() {
		t.Fatalf("output is not a regular file: %v %v", info, err)
	}
	got, _ = os.ReadFile(out)
	if !bytes.Equal(got, data) {
		t.Fatal("assembled bytes differ")
	}
}

// Tree assembly is atomic per file: a corrupt piece fails the
// file it feeds without truncating that file's previous contents,
// and files the assembly does not write — unrelated files already
// in the tree — survive untouched.
func TestAssembleTreeFailurePreservesFiles(t *testing.T) {
	root, m, files := multiFixture(t)
	st, err := Open(filepath.Join(t.TempDir(), "pieces"), m)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ImportPath(root); err != nil {
		t.Fatal(err)
	}
	// Corrupt the last piece on disk (feeds sub/b.txt).
	last := len(m.Pieces) - 1
	raw, err := os.ReadFile(st.piecePath(last))
	if err != nil {
		t.Fatal(err)
	}
	for i := range raw {
		raw[i] ^= 0xff
	}
	if err := os.WriteFile(st.piecePath(last), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(t.TempDir(), "downloaded")
	sentinel := []byte("old b, keep me")
	if err := os.MkdirAll(filepath.Join(out, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "sub", "b.txt"), sentinel, 0o644); err != nil {
		t.Fatal(err)
	}
	unrelated := []byte("not part of the swarm")
	if err := os.WriteFile(filepath.Join(out, "notes.txt"), unrelated, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := st.Assemble(out); err == nil {
		t.Fatal("assembled tree from a corrupt piece")
	}
	got, _ := os.ReadFile(filepath.Join(out, "sub", "b.txt"))
	if !bytes.Equal(got, sentinel) {
		t.Fatalf("failing file truncated or replaced: %q", got)
	}
	got, _ = os.ReadFile(filepath.Join(out, "notes.txt"))
	if !bytes.Equal(got, unrelated) {
		t.Fatalf("unrelated file touched: %q", got)
	}
	// Files assembled before the failure are complete, not partial.
	got, _ = os.ReadFile(filepath.Join(out, "a.txt"))
	if !bytes.Equal(got, files["a.txt"]) {
		t.Fatalf("a.txt = %q, want complete %q", got, files["a.txt"])
	}
	for _, dir := range []string{out, filepath.Join(out, "sub")} {
		if litter := tempLitter(t, dir); len(litter) > 0 {
			t.Fatalf("temporary files left in %s: %v", dir, litter)
		}
	}
}
