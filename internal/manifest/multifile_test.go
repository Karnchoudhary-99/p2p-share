package manifest

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func writeTree(t *testing.T) (string, map[string][]byte) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "album")
	files := map[string][]byte{
		"a.txt":          bytes.Repeat([]byte("a"), 10),
		"sub/b.txt":      bytes.Repeat([]byte("b"), 10),
		"sub/deep/c.bin": {1, 2, 3},
		"empty.txt":      {},
	}
	for rel, data := range files {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root, files
}

func TestBuildDirStreamSpansFiles(t *testing.T) {
	root, files := writeTree(t)
	m, err := BuildDir(root, 16)
	if err != nil {
		t.Fatal(err)
	}
	if !m.IsMultiFile() || m.Name != "album" || m.Size != 23 {
		t.Fatalf("%+v", m)
	}
	if len(m.Files) != 4 || m.Files[0].Path != "a.txt" || m.Files[1].Path != "empty.txt" {
		t.Fatalf("files %+v", m.Files)
	}
	// Pieces cover the concatenation a(10)+empty(0)+sub/b(10)+c(3):
	// piece 0 spans a.txt into sub/b.txt.
	stream := append(append(append([]byte{}, files["a.txt"]...), files["sub/b.txt"]...), files["sub/deep/c.bin"]...)
	if len(m.Pieces) != 2 || !m.VerifyPiece(0, stream[:16]) || !m.VerifyPiece(1, stream[16:]) {
		t.Fatalf("pieces %+v", m.Pieces)
	}
	if f := m.FileAt(12); f == nil || f.Path != "sub/b.txt" {
		t.Fatalf("FileAt(12) = %+v", f)
	}
	if m.FileAt(23) != nil || m.FileAt(-1) != nil {
		t.Fatal("FileAt outside stream returned a file")
	}
	// Save/load round-trips the file table and root.
	out := filepath.Join(t.TempDir(), "m.json")
	if err := m.Save(out); err != nil {
		t.Fatal(err)
	}
	got, err := Load(out)
	if err != nil || got.RootHash != m.RootHash || len(got.Files) != 4 {
		t.Fatalf("got %+v err %v", got, err)
	}
}

func TestBuildDirRootBindsFileTable(t *testing.T) {
	root, _ := writeTree(t)
	m1, err := BuildDir(root, 16)
	if err != nil {
		t.Fatal(err)
	}
	// Same bytes, different layout: renaming must change the root.
	if err := os.Rename(filepath.Join(root, "a.txt"), filepath.Join(root, "z.txt")); err != nil {
		t.Fatal(err)
	}
	m2, err := BuildDir(root, 16)
	if err != nil {
		t.Fatal(err)
	}
	if m1.RootHash == m2.RootHash {
		t.Fatal("root did not change when a file was renamed")
	}
	// Tampering with a path in saved JSON breaks validation (root).
	m1.Files[0].Path = "../escape.txt"
	if err := m1.Validate(); err == nil {
		t.Fatal("unsafe path validated")
	}
}

func TestValidateRejectsBadFileTables(t *testing.T) {
	root, _ := writeTree(t)
	base, err := BuildDir(root, 16)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(*Manifest){
		"duplicate":  func(m *Manifest) { m.Files[1].Path = m.Files[0].Path },
		"bad offset": func(m *Manifest) { m.Files[1].Offset++ },
		"abs path":   func(m *Manifest) { m.Files[0].Path = "/etc/passwd" },
		"dotdot":     func(m *Manifest) { m.Files[0].Path = "sub/../a.txt" },
		"backslash":  func(m *Manifest) { m.Files[0].Path = `sub\b.txt` },
		"neg size":   func(m *Manifest) { m.Files[0].Size = -1 },
	}
	for name, mutate := range cases {
		m := *base
		m.Files = append([]FileEntry(nil), base.Files...)
		mutate(&m)
		if err := m.Validate(); err == nil {
			t.Errorf("%s: validated", name)
		}
	}
	for _, p := range []string{"a.txt", "sub/b.txt", "a..b/c"} {
		if !SafeRelPath(p) {
			t.Errorf("SafeRelPath(%q) = false", p)
		}
	}
	for _, p := range []string{"", "/a", "a//b", "a/./b", "../a", "a/", `a\b`} {
		if SafeRelPath(p) {
			t.Errorf("SafeRelPath(%q) = true", p)
		}
	}
}

func TestBuildDirRejectsSymlinkAndEmpty(t *testing.T) {
	root := t.TempDir()
	if _, err := BuildDir(root, 16); err == nil {
		t.Fatal("empty directory accepted")
	}
	os.WriteFile(filepath.Join(root, "real.txt"), []byte("x"), 0o644)
	if err := os.Symlink(filepath.Join(root, "real.txt"), filepath.Join(root, "link.txt")); err != nil {
		t.Skipf("symlink unsupported: %v", err)
	}
	if _, err := BuildDir(root, 16); err == nil {
		t.Fatal("symlink accepted")
	}
	// BuildPath dispatches on directory vs file.
	m, err := BuildPath(filepath.Join(root, "real.txt"), 16)
	if err != nil || m.IsMultiFile() {
		t.Fatalf("BuildPath(file) = %+v, %v", m, err)
	}
}
