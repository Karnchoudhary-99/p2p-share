package store

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

// The fixture manifest is 100 bytes in 4 pieces of 32; at an 8-byte
// block size a full piece is 4 blocks.

func appendBlock(t *testing.T, s *Store, data []byte, index, blockSize, begin int) {
	t.Helper()
	end := begin + blockSize
	if end > len(piece(data, index)) {
		end = len(piece(data, index))
	}
	if err := s.AppendPartialBlock(index, blockSize, begin, piece(data, index)[begin:end]); err != nil {
		t.Fatal(err)
	}
}

func TestPartialRoundTrip(t *testing.T) {
	s, data := fixture(t)
	appendBlock(t, s, data, 1, 8, 0)
	appendBlock(t, s, data, 1, 8, 16)
	// A partial is not a held piece.
	if s.Has(1) || s.Count() != 0 {
		t.Fatal("partial counted as held piece")
	}
	if got := s.PartialIndexes(); len(got) != 1 || got[0] != 1 {
		t.Fatalf("partial indexes %v", got)
	}
	p, ok, err := s.LoadPartial(1, 8)
	if err != nil || !ok {
		t.Fatalf("load ok=%v err=%v", ok, err)
	}
	if p.Received() != 2 {
		t.Fatalf("received %d", p.Received())
	}
	want := []bool{true, false, true, false}
	for i, held := range want {
		if p.Have[i] != held {
			t.Fatalf("have[%d]=%v want %v", i, p.Have[i], held)
		}
		if held && !bytes.Equal(p.Data[i*8:(i+1)*8], piece(data, 1)[i*8:(i+1)*8]) {
			t.Fatalf("block %d bytes differ", i)
		}
	}
	// Appending more blocks extends the same file.
	appendBlock(t, s, data, 1, 8, 8)
	p, ok, err = s.LoadPartial(1, 8)
	if err != nil || !ok || p.Received() != 3 {
		t.Fatalf("after append ok=%v p=%v err=%v", ok, p, err)
	}
}

func TestPartialShortLastBlock(t *testing.T) {
	s, data := fixture(t)
	// A block size that does not divide the piece: 32 = 12+12+8.
	appendBlock(t, s, data, 2, 12, 24)
	p, ok, err := s.LoadPartial(2, 12)
	if err != nil || !ok {
		t.Fatalf("load ok=%v err=%v", ok, err)
	}
	if !bytes.Equal(p.Data[24:32], piece(data, 2)[24:32]) {
		t.Fatalf("short block %q", p.Data[24:32])
	}
}

func TestAppendPartialBlockRejectsBadInput(t *testing.T) {
	s, data := fixture(t)
	cases := []struct {
		name      string
		index     int
		blockSize int
		begin     int
		buf       []byte
	}{
		{"out of range", 99, 8, 0, make([]byte, 8)},
		{"zero block size", 0, 0, 0, make([]byte, 8)},
		{"unaligned begin", 0, 8, 4, make([]byte, 8)},
		{"begin past end", 0, 8, 32, make([]byte, 8)},
		{"negative begin", 0, 8, -8, make([]byte, 8)},
		{"short block", 0, 8, 0, make([]byte, 7)},
		{"long block", 0, 8, 0, make([]byte, 9)},
	}
	for _, tc := range cases {
		if err := s.AppendPartialBlock(tc.index, tc.blockSize, tc.begin, tc.buf); err == nil {
			t.Errorf("%s: appended without error", tc.name)
		}
	}
	if got := s.PartialIndexes(); len(got) != 0 {
		t.Fatalf("rejected appends left files %v", got)
	}
	// A piece already held whole takes no partial blocks.
	if err := s.Put(0, piece(data, 0)); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendPartialBlock(0, 8, 0, piece(data, 0)[:8]); err == nil {
		t.Fatal("partial block appended over held piece")
	}
}

func TestLoadPartialDiscardsUnusable(t *testing.T) {
	s, data := fixture(t)
	// Nothing saved: not an error, just nothing to resume.
	if _, ok, err := s.LoadPartial(0, 8); ok || err != nil {
		t.Fatalf("absent partial ok=%v err=%v", ok, err)
	}
	// Saved under a different block size: grid does not line up.
	appendBlock(t, s, data, 0, 8, 0)
	if _, ok, err := s.LoadPartial(0, 16); ok || err != nil {
		t.Fatalf("grid mismatch ok=%v err=%v", ok, err)
	}
	if got := s.PartialIndexes(); len(got) != 0 {
		t.Fatalf("mismatched partial not deleted: %v", got)
	}
	// Corrupt files are discarded, never trusted.
	for _, junk := range [][]byte{
		[]byte("not a partial at all"),
		[]byte("PSPART01\x00\x00"), // truncated header
	} {
		path := filepath.Join(s.Dir(), "000001.partial")
		if err := os.WriteFile(path, junk, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, ok, err := s.LoadPartial(1, 8); ok || err != nil {
			t.Fatalf("junk %q ok=%v err=%v", junk, ok, err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("junk partial not deleted: %v", err)
		}
	}
	// A record claiming an off-grid block poisons the file.
	appendBlock(t, s, data, 1, 8, 0)
	path := filepath.Join(s.Dir(), "000001.partial")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	// begin=4 (unaligned), length=8, then 8 bytes.
	if _, err := f.Write([]byte{0, 0, 0, 4, 0, 0, 0, 8, 1, 2, 3, 4, 5, 6, 7, 8}); err != nil {
		t.Fatal(err)
	}
	f.Close()
	if _, ok, err := s.LoadPartial(1, 8); ok || err != nil {
		t.Fatalf("off-grid record ok=%v err=%v", ok, err)
	}
}

func TestLoadPartialIgnoresTruncatedTail(t *testing.T) {
	s, data := fixture(t)
	appendBlock(t, s, data, 0, 8, 0)
	appendBlock(t, s, data, 0, 8, 8)
	// Simulate a crash mid-append: half of the next record.
	path := filepath.Join(s.Dir(), "000000.partial")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw[:len(raw)-3], 0o600); err != nil {
		t.Fatal(err)
	}
	p, ok, err := s.LoadPartial(0, 8)
	if err != nil || !ok {
		t.Fatalf("load ok=%v err=%v", ok, err)
	}
	if p.Received() != 1 || !p.Have[0] {
		t.Fatalf("received %d have %v", p.Received(), p.Have)
	}
	// The load repairs the torn tail, so appending the missing
	// block again produces a file that replays cleanly.
	appendBlock(t, s, data, 0, 8, 8)
	p, ok, err = s.LoadPartial(0, 8)
	if err != nil || !ok || p.Received() != 2 {
		t.Fatalf("after repair+append ok=%v p=%v err=%v", ok, p, err)
	}
	if !bytes.Equal(p.Data[:16], piece(data, 0)[:16]) {
		t.Fatalf("resumed bytes %q", p.Data[:16])
	}
}

func TestAppendPartialBlockRestartsOnGridChange(t *testing.T) {
	s, data := fixture(t)
	appendBlock(t, s, data, 0, 8, 0)
	// A later run with a different block size starts the file
	// over instead of appending unreadable records.
	appendBlock(t, s, data, 0, 16, 16)
	p, ok, err := s.LoadPartial(0, 16)
	if err != nil || !ok || p.Received() != 1 || !p.Have[1] {
		t.Fatalf("after grid change ok=%v p=%v err=%v", ok, p, err)
	}
}

func TestPutDeletesPartial(t *testing.T) {
	s, data := fixture(t)
	appendBlock(t, s, data, 2, 8, 0)
	if err := s.Put(2, piece(data, 2)); err != nil {
		t.Fatal(err)
	}
	if got := s.PartialIndexes(); len(got) != 0 {
		t.Fatalf("partial survived Put: %v", got)
	}
	if _, ok, err := s.LoadPartial(2, 8); ok || err != nil {
		t.Fatalf("load after Put ok=%v err=%v", ok, err)
	}
}

func TestPartialIndexesIgnoresJunk(t *testing.T) {
	s, _ := fixture(t)
	for _, name := range []string{"notes.partial", "000099.partial", ".partial-123", "000000.piece"} {
		if err := os.WriteFile(filepath.Join(s.Dir(), name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if got := s.PartialIndexes(); len(got) != 0 {
		t.Fatalf("junk listed as partials: %v", got)
	}
}
