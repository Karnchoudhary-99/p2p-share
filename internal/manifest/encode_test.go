package manifest

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestEncodeDecodeRoundTrip(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "hello.txt")
	os.WriteFile(src, bytes.Repeat([]byte("metadata!"), 50), 0o644)
	m, err := Build(src, 64)
	if err != nil {
		t.Fatal(err)
	}
	data, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	if got.RootHash != m.RootHash || got.Name != m.Name || len(got.Pieces) != len(m.Pieces) {
		t.Fatalf("decoded %+v, want root %s", got, m.RootHash)
	}
	// Re-encoding the decoded manifest is byte-identical: peers can
	// relay metadata without it drifting.
	again, err := got.Encode()
	if err != nil || !bytes.Equal(again, data) {
		t.Fatalf("re-encode differs: %v", err)
	}
}

func TestDecodeRejectsBadInput(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "hello.txt")
	os.WriteFile(src, []byte("hello"), 0o644)
	m, _ := Build(src, 64)
	data, _ := m.Encode()

	tampered := bytes.Replace(data, []byte(m.RootHash), []byte("0000000000000000000000000000000000000000000000000000000000000000"), 1)
	for name, in := range map[string][]byte{
		"empty":    nil,
		"not json": []byte("hello"),
		"trailing": append(append([]byte{}, data...), []byte("{}")...),
		"tampered": tampered,
		"oversize": bytes.Repeat([]byte(" "), MaxEncodedSize+1),
	} {
		if got, err := Decode(in); err == nil {
			t.Errorf("%s: Decode = %+v, want error", name, got)
		}
	}
	// Encode refuses an invalid manifest rather than serving it.
	m.Pieces[0].SHA256 = "zz"
	if _, err := m.Encode(); err == nil {
		t.Fatal("invalid manifest encoded")
	}
}
