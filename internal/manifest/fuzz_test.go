package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
)

// FuzzDecode feeds arbitrary bytes to Decode — the path a manifest
// takes when it arrives from a peer over the wire. Decode must never
// panic, and anything it accepts must be fully valid and survive an
// Encode -> Decode round trip with the same root hash, so a leecher
// can trust the piece table it just received.
func FuzzDecode(f *testing.F) {
	sum := sha256.Sum256([]byte("hello"))
	seed := &Manifest{
		Name:      "hello.txt",
		Size:      5,
		PieceSize: 1024,
		Pieces: []Piece{{
			Index: 0, Offset: 0, Length: 5,
			SHA256: hex.EncodeToString(sum[:]),
		}},
	}
	seed.RootHash = seed.computeRoot()
	if data, err := seed.Encode(); err == nil {
		f.Add(data)
	}
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"name":"x","size":-1}`))
	f.Add([]byte(`{"name":"../evil","size":0,"piece_size":1,"pieces":[],"root_hash":""}`))
	f.Add([]byte(`not json`))
	f.Add([]byte(``))
	f.Fuzz(func(t *testing.T, data []byte) {
		m, err := Decode(data)
		if err != nil {
			return
		}
		if err := m.Validate(); err != nil {
			t.Fatalf("Decode accepted a manifest Validate rejects: %v", err)
		}
		encoded, err := m.Encode()
		if err != nil {
			t.Fatalf("Encode of a decoded manifest failed: %v", err)
		}
		again, err := Decode(encoded)
		if err != nil {
			t.Fatalf("re-Decode of encoded manifest failed: %v", err)
		}
		if again.RootHash != m.RootHash || again.Name != m.Name ||
			again.Size != m.Size || len(again.Pieces) != len(m.Pieces) ||
			len(again.Files) != len(m.Files) {
			t.Fatalf("round trip changed manifest: %+v -> %+v", m, again)
		}
	})
}
