package store

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
)

func fixture(t *testing.T) (*Store, []byte) {
	t.Helper()
	data := bytes.Repeat([]byte("0123456789"), 10) // 100 bytes, 4 pieces of 32
	src := filepath.Join(t.TempDir(), "data.bin")
	os.WriteFile(src, data, 0o644)
	m, err := manifest.Build(src, 32)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(filepath.Join(t.TempDir(), "pieces"), m)
	if err != nil {
		t.Fatal(err)
	}
	return s, data
}

func piece(data []byte, i int) []byte {
	end := (i + 1) * 32
	if end > len(data) {
		end = len(data)
	}
	return data[i*32 : end]
}

func TestPutGetAndCorruptRejected(t *testing.T) {
	s, data := fixture(t)
	if err := s.Put(0, []byte("wrong")); err == nil {
		t.Fatal("corrupt piece stored")
	}
	if s.Has(0) {
		t.Fatal("rejected piece present")
	}
	if err := s.Put(0, piece(data, 0)); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(0)
	if err != nil || !bytes.Equal(got, piece(data, 0)) {
		t.Fatalf("got %q err %v", got, err)
	}
	if err := s.Put(99, nil); err == nil {
		t.Fatal("out-of-range index stored")
	}
}

func TestMissingCompleteAndAssemble(t *testing.T) {
	s, data := fixture(t)
	if got := s.Missing(); len(got) != 4 {
		t.Fatalf("missing %v", got)
	}
	out := filepath.Join(t.TempDir(), "out.bin")
	if err := s.Assemble(out); err == nil {
		t.Fatal("assembled incomplete file")
	}
	for i := 0; i < 4; i++ {
		if err := s.Put(i, piece(data, i)); err != nil {
			t.Fatal(err)
		}
	}
	if !s.Complete() || s.Count() != 4 {
		t.Fatal("not complete")
	}
	if err := s.Assemble(out); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(out)
	if !bytes.Equal(got, data) {
		t.Fatal("assembled bytes differ")
	}
}

func TestBitfield(t *testing.T) {
	s, data := fixture(t)
	s.Put(0, piece(data, 0))
	s.Put(2, piece(data, 2))
	bf := s.Bitfield()
	if len(bf) != 1 || bf[0] != 0b10100000 {
		t.Fatalf("bitfield %08b", bf)
	}
	if !HasBit(bf, 2) || HasBit(bf, 1) || HasBit(bf, 99) || HasBit(nil, 0) {
		t.Fatal("HasBit wrong")
	}
	// A peer claiming pieces 1 and 3: both are missing here.
	peer := []byte{0b01010000}
	if got := s.MissingFrom(peer); len(got) != 2 || got[0] != 1 || got[1] != 3 {
		t.Fatalf("MissingFrom %v", got)
	}
}

func TestImportFileSeedsStore(t *testing.T) {
	s, data := fixture(t)
	src := filepath.Join(t.TempDir(), "data.bin")
	os.WriteFile(src, data, 0o644)
	if err := s.ImportFile(src); err != nil {
		t.Fatal(err)
	}
	if !s.Complete() || s.Count() != 4 {
		t.Fatalf("after import: count %d complete %v", s.Count(), s.Complete())
	}
	if s.Manifest() == nil || s.Dir() == "" {
		t.Fatal("accessors empty")
	}
	// Importing again is harmless (resume / re-seed).
	if err := s.ImportFile(src); err != nil {
		t.Fatal(err)
	}
}

func TestImportFileRejectsWrongFile(t *testing.T) {
	s, data := fixture(t)
	dir := t.TempDir()

	// Same size, different bytes: piece hashes must catch it.
	wrong := bytes.Repeat([]byte("x"), len(data))
	p := filepath.Join(dir, "wrong.bin")
	os.WriteFile(p, wrong, 0o644)
	if err := s.ImportFile(p); err == nil {
		t.Fatal("imported a different file of the same size")
	}
	if s.Complete() {
		t.Fatal("store complete after rejected import")
	}

	// Different size is rejected before any piece is read.
	short := filepath.Join(dir, "short.bin")
	os.WriteFile(short, data[:10], 0o644)
	if err := s.ImportFile(short); err == nil {
		t.Fatal("imported a truncated file")
	}
	if err := s.ImportFile(filepath.Join(dir, "missing.bin")); err == nil {
		t.Fatal("imported a missing file")
	}
}

func TestConcurrentPutSamePiece(t *testing.T) {
	s, data := fixture(t)
	// Many goroutines delivering the same piece at once (duplicate
	// endgame deliveries) must leave one intact verified piece.
	errs := make(chan error, 32)
	for i := 0; i < 32; i++ {
		go func() { errs <- s.Put(1, piece(data, 1)) }()
	}
	for i := 0; i < 32; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	got, err := s.Get(1)
	if err != nil || !bytes.Equal(got, piece(data, 1)) {
		t.Fatalf("piece after concurrent puts: %q %v", got, err)
	}
	// No temp files left behind.
	entries, _ := os.ReadDir(s.Dir())
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".piece" {
			t.Fatalf("stray file %q in store dir", e.Name())
		}
	}
}
