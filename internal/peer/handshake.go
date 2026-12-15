// Package peer implements the p2p-share wire protocol: a handshake that
// pins the swarm to one manifest root hash, then length-prefixed messages
// (bitfield, have, request, piece, ...) over a stream connection.
//
// The layout deliberately mirrors the classic BitTorrent peer protocol
// where that helps familiarity, with one simplification: the swarm
// identity is the manifest root hash rather than an info-hash.
// Pieces are requested whole by default, or in sub-piece blocks with
// peers that advertise the block capability in the handshake.
package peer

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
)

// ProtocolName is sent at the start of every handshake. The trailing
// version lets a future incompatible protocol reject old peers cleanly
// instead of misparsing their messages.
const ProtocolName = "p2p-share/1"

// PeerIDLength is the fixed size of a peer identifier on the wire.
const PeerIDLength = 20

// RootHashLength is the size of a manifest root hash (SHA-256).
const RootHashLength = 32

// reservedLength is the size of the reserved/extension bytes in the
// handshake. Features negotiate a bit here instead of bumping the
// protocol name: a peer that does not know a bit ignores it, and the
// sender only uses the feature with peers that advertised it back.
const reservedLength = 8

// capabilityBlocks is the reserved bit advertising block-level
// requests (block.go). Byte 0, bit 0; every other reserved bit is
// still zero and must be ignored on receipt.
const capabilityBlocks = 0x01

// PeerID identifies one peer instance. It is not an identity or a
// credential — it exists so a peer can detect a connection to itself
// and so logs can tell connections apart.
type PeerID [PeerIDLength]byte

// String renders the peer ID as hex for logs.
func (id PeerID) String() string { return hex.EncodeToString(id[:]) }

// IsZero reports whether the ID is the all-zero value, which is never a
// valid peer ID on the wire.
func (id PeerID) IsZero() bool { return id == PeerID{} }

// NewPeerID generates a random peer ID with a client prefix, in the
// BitTorrent convention: "-PS0001-" followed by 12 random bytes.
func NewPeerID() (PeerID, error) {
	var id PeerID
	copy(id[:], "-PS0001-")
	if _, err := rand.Read(id[8:]); err != nil {
		return PeerID{}, fmt.Errorf("generate peer ID: %w", err)
	}
	return id, nil
}

// RootHashFromHex parses a manifest root hash (hex SHA-256) into the
// fixed-size form carried by the handshake.
func RootHashFromHex(s string) ([RootHashLength]byte, error) {
	var root [RootHashLength]byte
	raw, err := hex.DecodeString(s)
	if err != nil {
		return root, fmt.Errorf("root hash is not hex: %w", err)
	}
	if len(raw) != RootHashLength {
		return root, fmt.Errorf("root hash is %d bytes, want %d", len(raw), RootHashLength)
	}
	copy(root[:], raw)
	return root, nil
}

// Handshake is the first thing each side sends on a new connection:
//
//	[1 byte: len(ProtocolName)][ProtocolName][8 reserved][32 root hash][20 peer ID]
//
// A peer that receives a handshake for a different root hash is talking
// to a different swarm and must hang up: pieces from another file are
// useless here and would only fail verification later.
type Handshake struct {
	RootHash [RootHashLength]byte
	PeerID   PeerID
	Reserved [reservedLength]byte
}

// handshakeSize is the total encoded size of a Handshake.
const handshakeSize = 1 + len(ProtocolName) + reservedLength + RootHashLength + PeerIDLength

var (
	// ErrBadProtocol means the peer is not speaking this protocol
	// (wrong name or version in the handshake).
	ErrBadProtocol = errors.New("peer is not speaking " + ProtocolName)
	// ErrRootHashMismatch means the peer is in a different swarm.
	ErrRootHashMismatch = errors.New("peer handshake root hash mismatch")
	// ErrZeroPeerID means the peer sent an all-zero peer ID.
	ErrZeroPeerID = errors.New("peer sent a zero peer ID")
)

// Encode serialises the handshake for the wire.
func (h *Handshake) Encode() []byte {
	buf := make([]byte, 0, handshakeSize)
	buf = append(buf, byte(len(ProtocolName)))
	buf = append(buf, ProtocolName...)
	buf = append(buf, h.Reserved[:]...)
	buf = append(buf, h.RootHash[:]...)
	buf = append(buf, h.PeerID[:]...)
	return buf
}

// WriteHandshake writes h to w in a single Write, so a concurrent
// reader on an unbuffered transport (net.Pipe, tests) sees it whole.
func WriteHandshake(w io.Writer, h *Handshake) error {
	if h.PeerID.IsZero() {
		return ErrZeroPeerID
	}
	_, err := w.Write(h.Encode())
	return err
}

// ReadHandshake reads and validates one handshake from r. The reserved
// bytes are preserved but not interpreted, so future extensions can
// negotiate feature bits without breaking this reader.
func ReadHandshake(r io.Reader) (*Handshake, error) {
	var lenBuf [1]byte
	if _, err := io.ReadFull(r, lenBuf[:]); err != nil {
		return nil, fmt.Errorf("read handshake: %w", err)
	}
	if int(lenBuf[0]) != len(ProtocolName) {
		return nil, fmt.Errorf("%w (name length %d)", ErrBadProtocol, lenBuf[0])
	}
	rest := make([]byte, handshakeSize-1)
	if _, err := io.ReadFull(r, rest); err != nil {
		return nil, fmt.Errorf("read handshake: %w", err)
	}
	if name := string(rest[:len(ProtocolName)]); name != ProtocolName {
		return nil, fmt.Errorf("%w (got %q)", ErrBadProtocol, name)
	}
	rest = rest[len(ProtocolName):]
	h := &Handshake{}
	copy(h.Reserved[:], rest[:reservedLength])
	rest = rest[reservedLength:]
	copy(h.RootHash[:], rest[:RootHashLength])
	rest = rest[RootHashLength:]
	copy(h.PeerID[:], rest[:PeerIDLength])
	if h.PeerID.IsZero() {
		return nil, ErrZeroPeerID
	}
	return h, nil
}

// CheckRoot reports ErrRootHashMismatch unless the handshake is for
// exactly the expected swarm.
func (h *Handshake) CheckRoot(expected [RootHashLength]byte) error {
	if !bytes.Equal(h.RootHash[:], expected[:]) {
		return fmt.Errorf("%w: peer has %x, want %x", ErrRootHashMismatch, h.RootHash, expected)
	}
	return nil
}

// SupportsBlocks reports whether this handshake advertised
// block-level requests. A peer that did not must only be sent
// whole-piece requests: it would reject block message types as
// unknown and drop the connection.
func (h *Handshake) SupportsBlocks() bool {
	return h.Reserved[0]&capabilityBlocks != 0
}

// SetSupportsBlocks marks this handshake as block-capable.
func (h *Handshake) SetSupportsBlocks() {
	h.Reserved[0] |= capabilityBlocks
}
