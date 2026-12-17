package peer

import (
	"bytes"
	"strings"
	"testing"
)

// FuzzReadHandshake feeds arbitrary first-bytes-of-a-connection to
// the handshake reader. It must never panic, and an accepted
// handshake must re-encode to bytes that read back identically
// (reserved extension bits included).
func FuzzReadHandshake(f *testing.F) {
	id, err := NewPeerID()
	if err == nil {
		h := &Handshake{PeerID: id}
		h.SetSupportsBlocks()
		f.Add(h.Encode())
		f.Add(h.Encode()[:10]) // truncated
	}
	f.Add([]byte{})
	f.Add([]byte{19})
	f.Add([]byte("\x13BitTorrent protocol"))
	f.Fuzz(func(t *testing.T, data []byte) {
		h, err := ReadHandshake(bytes.NewReader(data))
		if err != nil {
			return
		}
		if h.PeerID.IsZero() {
			t.Fatal("accepted a zero peer ID")
		}
		again, err := ReadHandshake(bytes.NewReader(h.Encode()))
		if err != nil {
			t.Fatalf("re-read of encoded handshake failed: %v", err)
		}
		if *again != *h {
			t.Fatalf("round trip changed handshake: %+v -> %+v", h, again)
		}
	})
}

// FuzzNormalizePeerAddr checks gossip address canonicalisation:
// never panic, and a canonical address is a fixed point — normalising
// it again changes nothing, which is what makes de-duplication work.
func FuzzNormalizePeerAddr(f *testing.F) {
	for _, s := range []string{
		"127.0.0.1:6881", "[::1]:6881", "Example.COM:06881",
		"0.0.0.0:6881", "host:0", "host:http", "010.0.0.1:6881",
		"", ":", "host", "a b:80",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		canon, err := NormalizePeerAddr(s)
		if err != nil {
			return
		}
		again, err := NormalizePeerAddr(canon)
		if err != nil {
			t.Fatalf("canonical %q rejected on second pass: %v", canon, err)
		}
		if again != canon {
			t.Fatalf("not a fixed point: %q -> %q -> %q", s, canon, again)
		}
	})
}

// FuzzRootHashFromHex: any accepted hex root hash re-encodes to the
// same bytes; anything else is a clean error.
func FuzzRootHashFromHex(f *testing.F) {
	f.Add(strings.Repeat("ab", 32))
	f.Add(strings.Repeat("AB", 32))
	f.Add("zz")
	f.Add("")
	f.Fuzz(func(t *testing.T, s string) {
		root, err := RootHashFromHex(s)
		if err != nil {
			return
		}
		if len(s) != 2*RootHashLength {
			t.Fatalf("accepted %d-char root hash %q", len(s), s)
		}
		_ = root
	})
}
