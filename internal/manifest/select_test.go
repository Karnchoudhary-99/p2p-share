package manifest

import (
	"reflect"
	"testing"
)

// writeTree layout (piece size 16): a.txt 10B @0, empty.txt 0B @10,
// sub/b.txt 10B @10, sub/deep/c.bin 3B @20; pieces: 0=[0,16), 1=[16,23).
func TestSelectExactAndDirectory(t *testing.T) {
	root, _ := writeTree(t)
	m, err := BuildDir(root, 16)
	if err != nil {
		t.Fatal(err)
	}

	sel, err := m.Select([]string{"sub/b.txt"})
	if err != nil {
		t.Fatal(err)
	}
	// b.txt spans bytes 10..20, so both pieces are needed even
	// though piece 0 also carries a.txt bytes.
	if !reflect.DeepEqual(sel.Pieces, []int{0, 1}) || sel.Bytes != 10 || len(sel.Files) != 1 {
		t.Fatalf("sel %+v", sel)
	}

	// Directory prefix, with and without trailing slash, plus an
	// overlapping exact file: de-duplicated, manifest order.
	for _, paths := range [][]string{{"sub"}, {"sub/"}, {"sub/deep/c.bin", "sub"}} {
		sel, err := m.Select(paths)
		if err != nil {
			t.Fatal(err)
		}
		if len(sel.Files) != 2 || sel.Files[0].Path != "sub/b.txt" || sel.Files[1].Path != "sub/deep/c.bin" {
			t.Fatalf("%v: files %+v", paths, sel.Files)
		}
		if sel.Bytes != 13 {
			t.Fatalf("%v: bytes %d", paths, sel.Bytes)
		}
	}

	// An empty file needs no pieces at all.
	sel, err = m.Select([]string{"empty.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if len(sel.Pieces) != 0 || sel.Bytes != 0 || len(sel.Files) != 1 {
		t.Fatalf("empty sel %+v", sel)
	}

	// Selecting everything needs every piece exactly once.
	sel, err = m.Select([]string{"a.txt", "empty.txt", "sub"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sel.Pieces, []int{0, 1}) || sel.Bytes != m.Size {
		t.Fatalf("all sel %+v", sel)
	}
}

func TestSelectRejectsUnknownAndSingleFile(t *testing.T) {
	root, _ := writeTree(t)
	m, err := BuildDir(root, 16)
	if err != nil {
		t.Fatal(err)
	}
	for _, paths := range [][]string{
		{"nope.txt"},
		{"sub/nope.txt"},
		{"a.txt/nope"}, // a file is not a directory prefix
		{""},
		{},
		{"a.txt", "ghost.txt"}, // one bad path fails the whole selection
	} {
		if _, err := m.Select(paths); err == nil {
			t.Errorf("Select(%v) succeeded", paths)
		}
	}

	single, err := Build(root+"/a.txt", 16)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := single.Select([]string{"a.txt"}); err == nil {
		t.Fatal("single-file manifest accepted a selection")
	}
}

func TestPieceRange(t *testing.T) {
	root, _ := writeTree(t)
	m, err := BuildDir(root, 16)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][3]any{
		"a.txt":          {0, 0, true},
		"empty.txt":      {0, 0, false},
		"sub/b.txt":      {0, 1, true},
		"sub/deep/c.bin": {1, 1, true},
	}
	for _, f := range m.Files {
		first, last, ok := m.PieceRange(f)
		w := want[f.Path]
		if first != w[0] || last != w[1] || ok != w[2] {
			t.Errorf("%s: range %d-%d ok=%v, want %v", f.Path, first, last, ok, w)
		}
	}
}
