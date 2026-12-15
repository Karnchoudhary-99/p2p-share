package store

import (
	"bytes"
	"os"
	"testing"
	"time"
)

func TestGetRange(t *testing.T) {
	s, data := fixture(t)
	if err := s.Put(1, piece(data, 1)); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetRange(1, 10, 12)
	if err != nil || !bytes.Equal(got, piece(data, 1)[10:22]) {
		t.Fatalf("range = %q err %v", got, err)
	}
	// Whole-piece range and the short last piece.
	if got, err := s.GetRange(1, 0, 32); err != nil || !bytes.Equal(got, piece(data, 1)) {
		t.Fatalf("whole range err %v", err)
	}
	for _, tc := range []struct{ index, begin, length int }{
		{-1, 0, 1}, {99, 0, 1}, {1, -1, 1}, {1, 0, 0}, {1, 0, -3},
		{1, 31, 2}, {1, 32, 1}, {1, 0, 33},
	} {
		if _, err := s.GetRange(tc.index, tc.begin, tc.length); err == nil {
			t.Errorf("GetRange%+v succeeded", tc)
		}
	}
	// A piece not held cannot be ranged.
	if _, err := s.GetRange(2, 0, 1); err == nil {
		t.Error("GetRange of unheld piece succeeded")
	}
}

func TestGetRangeDetectsOnDiskCorruption(t *testing.T) {
	s, data := fixture(t)
	if err := s.Put(0, piece(data, 0)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetRange(0, 0, 8); err != nil {
		t.Fatal(err)
	}
	// Corrupt the piece file in place, same size, newer mtime: the
	// verified-stat cache must not let the bad bytes be served.
	path := s.piecePath(0)
	bad := bytes.Repeat([]byte("x"), 32)
	if err := os.WriteFile(path, bad, 0o644); err != nil {
		t.Fatal(err)
	}
	later := time.Now().Add(time.Second)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetRange(0, 0, 8); err == nil {
		t.Fatal("corrupt piece range served")
	}
	// Restoring the real bytes (newer stat again) serves fine.
	if err := os.WriteFile(path, piece(data, 0), 0o644); err != nil {
		t.Fatal(err)
	}
	later = later.Add(time.Second)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetRange(0, 4, 8)
	if err != nil || !bytes.Equal(got, piece(data, 0)[4:12]) {
		t.Fatalf("restored range = %q err %v", got, err)
	}
}
