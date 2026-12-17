package store

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func conflict(t *testing.T, s *Store, dest string) (string, string) {
	t.Helper()
	path, reason, err := s.OutputConflict(dest, nil)
	if err != nil {
		t.Fatal(err)
	}
	return path, reason
}

func TestOutputConflictSingleFile(t *testing.T) {
	s, data := fixture(t)
	dir := t.TempDir()
	out := filepath.Join(dir, "out.bin")

	// Nothing there: safe, even with an empty store.
	if path, _ := conflict(t, s, out); path != "" {
		t.Fatalf("missing output conflicts: %s", path)
	}
	// Identical content: proven by piece hashes, safe with an
	// empty store (re-running a finished get).
	if err := os.WriteFile(out, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if path, reason := conflict(t, s, out); path != "" {
		t.Fatalf("identical output conflicts: %s (%s)", path, reason)
	}
	// Same size, different bytes: conflict.
	other := bytes.Repeat([]byte("z"), len(data))
	if err := os.WriteFile(out, other, 0o644); err != nil {
		t.Fatal(err)
	}
	if path, reason := conflict(t, s, out); path != out || reason == "" {
		t.Fatalf("different output: path %q reason %q", path, reason)
	}
	// Wrong size: conflict.
	if err := os.WriteFile(out, []byte("short"), 0o644); err != nil {
		t.Fatal(err)
	}
	if path, _ := conflict(t, s, out); path != out {
		t.Fatalf("wrong-size output: path %q", path)
	}
	// A directory where the file belongs: conflict.
	if err := os.Remove(out); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(out, 0o755); err != nil {
		t.Fatal(err)
	}
	if path, _ := conflict(t, s, out); path != out {
		t.Fatalf("directory output: path %q", path)
	}
	// A symlink to identical content still conflicts: replacing
	// the link must be explicit.
	if err := os.Remove(out); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, "target.bin")
	if err := os.WriteFile(target, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, out); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if path, _ := conflict(t, s, out); path != out {
		t.Fatalf("symlink output: path %q", path)
	}
}

func TestOutputConflictTree(t *testing.T) {
	root, m, files := multiFixture(t)
	st, err := Open(filepath.Join(t.TempDir(), "pieces"), m)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "downloaded")

	// Nothing there: safe.
	if path, _ := conflict(t, st, out); path != "" {
		t.Fatalf("missing tree conflicts: %s", path)
	}
	// A plain file where the tree belongs: conflict.
	if err := os.WriteFile(out, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if path, _ := conflict(t, st, out); path != out {
		t.Fatalf("file-as-tree: path %q", path)
	}
	if err := os.Remove(out); err != nil {
		t.Fatal(err)
	}

	// Existing tree with only unrelated files: safe, they merge.
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "notes.txt"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	if path, reason := conflict(t, st, out); path != "" {
		t.Fatalf("unrelated tree file conflicts: %s (%s)", path, reason)
	}

	// Same-size a.txt but pieces not held: cannot be proven
	// identical, so it conflicts — the safe pre-download answer.
	if err := os.WriteFile(filepath.Join(out, "a.txt"), files["a.txt"], 0o644); err != nil {
		t.Fatal(err)
	}
	if path, _ := conflict(t, st, out); path != filepath.Join(out, "a.txt") {
		t.Fatalf("unproven tree file: path %q", path)
	}

	// Once pieces are held, identical files are proven and the
	// whole assembled tree is safe to re-run over.
	if err := st.ImportPath(root); err != nil {
		t.Fatal(err)
	}
	if err := st.Assemble(out); err != nil {
		t.Fatal(err)
	}
	if path, reason := conflict(t, st, out); path != "" {
		t.Fatalf("identical tree conflicts: %s (%s)", path, reason)
	}

	// One changed byte (same size) is a conflict naming that file.
	p := filepath.Join(out, "sub", "b.txt")
	raw, _ := os.ReadFile(p)
	raw[0] ^= 0xff
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if path, _ := conflict(t, st, out); path != p {
		t.Fatalf("changed tree file: path %q, want %q", path, p)
	}

	// A selection only checks its own files: the changed b.txt
	// does not block re-fetching a.txt into the same tree.
	sel, err := m.Select([]string{"a.txt"})
	if err != nil {
		t.Fatal(err)
	}
	path, reason, err := st.OutputConflict(out, sel)
	if err != nil {
		t.Fatal(err)
	}
	if path != "" {
		t.Fatalf("selection conflicts on unselected file: %s (%s)", path, reason)
	}
}
