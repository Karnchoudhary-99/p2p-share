package store

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// multiFixture layout (piece size 16): a.txt 10B @0, c.bin 5B @10,
// empty.txt 0B @15, sub/b.txt 10B @15. Piece 0 = a.txt+c.bin+1 byte
// of sub/b.txt; piece 1 = the rest of sub/b.txt.
func TestAssembleSelectionOnlyWritesSelected(t *testing.T) {
	root, m, files := multiFixture(t)
	st, err := Open(filepath.Join(t.TempDir(), "pieces"), m)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.ImportPath(root); err != nil {
		t.Fatal(err)
	}
	sel, err := m.Select([]string{"sub"})
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "downloaded")
	if err := st.AssembleSelection(out, sel); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(out, "sub", "b.txt"))
	if err != nil || !bytes.Equal(got, files["sub/b.txt"]) {
		t.Fatalf("sub/b.txt: %q err %v", got, err)
	}
	// Unselected files must not exist, not even as placeholders.
	for _, rel := range []string{"a.txt", "c.bin", "empty.txt"} {
		if _, err := os.Stat(filepath.Join(out, rel)); !os.IsNotExist(err) {
			t.Errorf("unselected %s exists (err %v)", rel, err)
		}
	}
}

func TestAssembleSelectionFromPartialStore(t *testing.T) {
	_, m, files := multiFixture(t)
	st, err := Open(filepath.Join(t.TempDir(), "pieces"), m)
	if err != nil {
		t.Fatal(err)
	}
	// Hold only piece 0: enough for a.txt, not for sub/b.txt.
	stream := append(append(append([]byte{}, files["a.txt"]...), files["c.bin"]...), files["sub/b.txt"]...)
	if err := st.Put(0, stream[:16]); err != nil {
		t.Fatal(err)
	}
	if st.Complete() {
		t.Fatal("store unexpectedly complete")
	}

	selA, err := m.Select([]string{"a.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if !st.HasAll(selA.Pieces) || len(st.MissingPieces(selA.Pieces)) != 0 {
		t.Fatalf("a.txt pieces %v not all held", selA.Pieces)
	}
	out := filepath.Join(t.TempDir(), "out")
	if err := st.AssembleSelection(out, selA); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(filepath.Join(out, "a.txt"))
	if !bytes.Equal(got, files["a.txt"]) {
		t.Fatalf("a.txt = %q", got)
	}

	selSub, err := m.Select([]string{"sub/b.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if st.HasAll(selSub.Pieces) {
		t.Fatal("sub/b.txt pieces reported held")
	}
	if missing := st.MissingPieces(selSub.Pieces); len(missing) != 1 || missing[0] != 1 {
		t.Fatalf("missing %v, want [1]", missing)
	}
	if err := st.AssembleSelection(filepath.Join(t.TempDir(), "out2"), selSub); err == nil {
		t.Fatal("selection assembled without its pieces")
	}

	// A selection of only empty files needs no pieces at all.
	selEmpty, err := m.Select([]string{"empty.txt"})
	if err != nil {
		t.Fatal(err)
	}
	outEmpty := filepath.Join(t.TempDir(), "out3")
	if err := st.AssembleSelection(outEmpty, selEmpty); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(outEmpty, "empty.txt")); err != nil || info.Size() != 0 {
		t.Fatalf("empty.txt: info %v err %v", info, err)
	}
	if err := st.AssembleSelection(outEmpty, nil); err == nil {
		t.Fatal("nil selection assembled")
	}
}
