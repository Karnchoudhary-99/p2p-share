package manifest

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, data []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "data.bin")
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBuildChunksAndShortLastPiece(t *testing.T) {
	data := bytes.Repeat([]byte("abcd"), 10) // 40 bytes
	m, err := Build(writeFile(t, data), 16)
	if err != nil {
		t.Fatal(err)
	}
	if m.Size != 40 || len(m.Pieces) != 3 {
		t.Fatalf("size=%d pieces=%d", m.Size, len(m.Pieces))
	}
	if m.Pieces[2].Length != 8 || m.Pieces[2].Offset != 32 {
		t.Fatalf("last piece %+v", m.Pieces[2])
	}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
	for i, p := range m.Pieces {
		if !m.VerifyPiece(i, data[p.Offset:p.Offset+p.Length]) {
			t.Fatalf("piece %d should verify", i)
		}
	}
}

func TestBuildEmptyFile(t *testing.T) {
	m, err := Build(writeFile(t, nil), 16)
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Pieces) != 0 || m.Size != 0 {
		t.Fatalf("%+v", m)
	}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestVerifyPieceRejectsCorruption(t *testing.T) {
	m, _ := Build(writeFile(t, []byte("0123456789abcdef")), 16)
	if m.VerifyPiece(0, []byte("0123456789abcdeX")) {
		t.Fatal("corrupt piece verified")
	}
	if m.VerifyPiece(0, []byte("short")) || m.VerifyPiece(9, nil) || m.VerifyPiece(-1, nil) {
		t.Fatal("bad length/index verified")
	}
}

func TestSaveLoadRoundTripAndTamper(t *testing.T) {
	m, _ := Build(writeFile(t, bytes.Repeat([]byte("x"), 100)), 32)
	out := filepath.Join(t.TempDir(), "m.json")
	if err := m.Save(out); err != nil {
		t.Fatal(err)
	}
	got, err := Load(out)
	if err != nil || got.RootHash != m.RootHash || len(got.Pieces) != 4 {
		t.Fatalf("got %+v err %v", got, err)
	}
	raw, _ := os.ReadFile(out)
	raw = bytes.Replace(raw, []byte(`"size": 100`), []byte(`"size": 101`), 1)
	os.WriteFile(out, raw, 0o644)
	if _, err := Load(out); err == nil {
		t.Fatal("tampered manifest loaded")
	}
}

func TestBuildDirectoryFails(t *testing.T) {
	if _, err := Build(t.TempDir(), 16); err == nil {
		t.Fatal("directory accepted")
	}
}
