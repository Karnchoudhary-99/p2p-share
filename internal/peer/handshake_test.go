package peer

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func testRoot(t *testing.T) [RootHashLength]byte {
	t.Helper()
	root, err := RootHashFromHex(strings.Repeat("ab", RootHashLength))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func testHandshake(t *testing.T) *Handshake {
	t.Helper()
	id, err := NewPeerID()
	if err != nil {
		t.Fatal(err)
	}
	return &Handshake{RootHash: testRoot(t), PeerID: id}
}

func TestHandshakeRoundTrip(t *testing.T) {
	want := testHandshake(t)
	want.Reserved[0] = 0x80 // reserved bytes survive untouched
	var buf bytes.Buffer
	if err := WriteHandshake(&buf, want); err != nil {
		t.Fatal(err)
	}
	if buf.Len() != handshakeSize {
		t.Fatalf("encoded %d bytes, want %d", buf.Len(), handshakeSize)
	}
	got, err := ReadHandshake(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if *got != *want {
		t.Fatalf("round trip changed handshake:\n got %+v\nwant %+v", got, want)
	}
}

func TestNewPeerIDShape(t *testing.T) {
	a, err := NewPeerID()
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewPeerID()
	if err != nil {
		t.Fatal(err)
	}
	if string(a[:8]) != "-PS0001-" {
		t.Fatalf("peer ID %q lacks client prefix", a)
	}
	if a == b || a.IsZero() {
		t.Fatal("peer IDs must be random and non-zero")
	}
	if len(a.String()) != 2*PeerIDLength {
		t.Fatalf("String() = %q", a.String())
	}
}

func TestReadHandshakeRejectsWrongProtocol(t *testing.T) {
	raw := testHandshake(t).Encode()
	copy(raw[1:], "p2p-share/2") // same length, wrong version
	if _, err := ReadHandshake(bytes.NewReader(raw)); !errors.Is(err, ErrBadProtocol) {
		t.Fatalf("wrong version: err = %v", err)
	}
	raw[0] = 19 // BitTorrent's name length
	if _, err := ReadHandshake(bytes.NewReader(raw)); !errors.Is(err, ErrBadProtocol) {
		t.Fatalf("wrong name length: err = %v", err)
	}
}

func TestReadHandshakeRejectsTruncationAndZeroID(t *testing.T) {
	raw := testHandshake(t).Encode()
	for _, n := range []int{0, 1, 5, len(raw) - 1} {
		if _, err := ReadHandshake(bytes.NewReader(raw[:n])); err == nil {
			t.Fatalf("truncated to %d bytes accepted", n)
		}
	}
	zero := &Handshake{RootHash: testRoot(t)}
	if err := WriteHandshake(&bytes.Buffer{}, zero); !errors.Is(err, ErrZeroPeerID) {
		t.Fatalf("writing zero ID: err = %v", err)
	}
	if _, err := ReadHandshake(bytes.NewReader(zero.Encode())); !errors.Is(err, ErrZeroPeerID) {
		t.Fatalf("reading zero ID: err = %v", err)
	}
}

func TestCheckRoot(t *testing.T) {
	h := testHandshake(t)
	if err := h.CheckRoot(testRoot(t)); err != nil {
		t.Fatal(err)
	}
	other, _ := RootHashFromHex(strings.Repeat("cd", RootHashLength))
	if err := h.CheckRoot(other); !errors.Is(err, ErrRootHashMismatch) {
		t.Fatalf("err = %v", err)
	}
}

func TestRootHashFromHexRejectsBadInput(t *testing.T) {
	for _, s := range []string{"", "zz", strings.Repeat("ab", 16), strings.Repeat("ab", 33)} {
		if _, err := RootHashFromHex(s); err == nil {
			t.Fatalf("accepted root hash %q", s)
		}
	}
}
