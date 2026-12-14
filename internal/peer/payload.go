package peer

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
)

// This file gives each message type a typed constructor and parser so
// callers never hand-assemble payload bytes. Parsers validate payload
// shape strictly: a malformed payload is a protocol violation, and the
// connection should be dropped rather than the message half-applied.

var (
	// ErrMalformedPayload means a payload does not match its type's layout.
	ErrMalformedPayload = errors.New("malformed message payload")
	// ErrIndexOutOfRange means a piece index cannot be represented or
	// does not exist in the swarm.
	ErrIndexOutOfRange = errors.New("piece index out of range")
)

// Simple state messages carry no payload.
func NewChoke() *Message         { return &Message{Type: MsgChoke} }
func NewUnchoke() *Message       { return &Message{Type: MsgUnchoke} }
func NewInterested() *Message    { return &Message{Type: MsgInterested} }
func NewNotInterested() *Message { return &Message{Type: MsgNotInterested} }

// indexMessage builds a have/request/cancel-style message.
func indexMessage(t MessageType, index int) (*Message, error) {
	if index < 0 || int64(index) > math.MaxUint32 {
		return nil, fmt.Errorf("%w: %d", ErrIndexOutOfRange, index)
	}
	payload := make([]byte, 4)
	binary.BigEndian.PutUint32(payload, uint32(index))
	return &Message{Type: t, Payload: payload}, nil
}

// NewHave announces that the sender now holds piece index.
func NewHave(index int) (*Message, error) { return indexMessage(MsgHave, index) }

// NewRequest asks the receiver to send piece index whole.
func NewRequest(index int) (*Message, error) { return indexMessage(MsgRequest, index) }

// NewCancel withdraws a previous request for piece index.
func NewCancel(index int) (*Message, error) { return indexMessage(MsgCancel, index) }

// Index parses the piece index carried by have/request/cancel messages.
func (m *Message) Index() (int, error) {
	switch m.Type {
	case MsgHave, MsgRequest, MsgCancel:
	default:
		return 0, fmt.Errorf("%w: %s carries no index", ErrMalformedPayload, m.Type)
	}
	if len(m.Payload) != 4 {
		return 0, fmt.Errorf("%w: %s payload is %d bytes, want 4", ErrMalformedPayload, m.Type, len(m.Payload))
	}
	return int(binary.BigEndian.Uint32(m.Payload)), nil
}

// NewPiece carries one whole piece: 4-byte index followed by the data.
// The data is copied so later mutation of the caller's buffer (for
// example reusing a store read buffer) cannot corrupt the message.
func NewPiece(index int, data []byte) (*Message, error) {
	msg, err := indexMessage(MsgPiece, index)
	if err != nil {
		return nil, err
	}
	msg.Payload = append(msg.Payload, data...)
	return msg, nil
}

// PieceData parses a piece message into its index and data. The data
// aliases the message payload; copy it before retaining it past the
// message's lifetime. Verification against the manifest is the
// receiver's job (store.Put does it) — this only checks the shape.
func (m *Message) PieceData() (index int, data []byte, err error) {
	if m.Type != MsgPiece {
		return 0, nil, fmt.Errorf("%w: %s is not a piece", ErrMalformedPayload, m.Type)
	}
	if len(m.Payload) < 4 {
		return 0, nil, fmt.Errorf("%w: piece payload is %d bytes, want at least 4", ErrMalformedPayload, len(m.Payload))
	}
	return int(binary.BigEndian.Uint32(m.Payload)), m.Payload[4:], nil
}

// NewBitfield carries the sender's packed held-piece bits, MSB-first
// (the layout store.Bitfield produces). The bytes are copied.
func NewBitfield(bitfield []byte) *Message {
	return &Message{Type: MsgBitfield, Payload: append([]byte(nil), bitfield...)}
}

// BitfieldLength is the byte length of a bitfield for numPieces pieces.
func BitfieldLength(numPieces int) int {
	if numPieces <= 0 {
		return 0
	}
	return (numPieces + 7) / 8
}

// ValidateBitfield checks that payload is exactly the right length for
// numPieces and that the spare bits past the last piece are zero. A
// peer setting spare bits is either buggy or probing; either way its
// claims about real pieces cannot be trusted at face value, so the
// message is rejected whole instead of masked.
func ValidateBitfield(payload []byte, numPieces int) error {
	want := BitfieldLength(numPieces)
	if len(payload) != want {
		return fmt.Errorf("%w: bitfield is %d bytes for %d pieces, want %d",
			ErrMalformedPayload, len(payload), numPieces, want)
	}
	if spare := want*8 - numPieces; spare > 0 && want > 0 {
		mask := byte((1 << uint(spare)) - 1)
		if payload[want-1]&mask != 0 {
			return fmt.Errorf("%w: bitfield sets %d spare bits past piece %d",
				ErrMalformedPayload, spare, numPieces-1)
		}
	}
	return nil
}

// Bitfield parses and validates a bitfield message for a swarm of
// numPieces pieces, returning a copy the caller may retain and update
// as have messages arrive.
func (m *Message) Bitfield(numPieces int) ([]byte, error) {
	if m.Type != MsgBitfield {
		return nil, fmt.Errorf("%w: %s is not a bitfield", ErrMalformedPayload, m.Type)
	}
	if err := ValidateBitfield(m.Payload, numPieces); err != nil {
		return nil, err
	}
	return append([]byte(nil), m.Payload...), nil
}

// NewMetadataRequest asks the receiver to send the swarm's manifest.
// It carries no payload: the handshake already pinned the root hash,
// so there is exactly one manifest the receiver may answer with.
func NewMetadataRequest() *Message { return &Message{Type: MsgMetadataRequest} }

// NewMetadata carries the manifest JSON answering a metadata
// request. The bytes are copied. Whether the manifest is the one
// the requester asked for — root hash, piece table, file table —
// is the receiver's check (manifest.Decode plus a root comparison);
// this only enforces the wire shape.
func NewMetadata(manifestJSON []byte) (*Message, error) {
	if len(manifestJSON) == 0 {
		return nil, fmt.Errorf("%w: metadata payload is empty", ErrMalformedPayload)
	}
	if len(manifestJSON) > MaxPayloadSize {
		return nil, fmt.Errorf("%w: metadata is %d bytes", ErrMessageTooLarge, len(manifestJSON))
	}
	return &Message{Type: MsgMetadata, Payload: append([]byte(nil), manifestJSON...)}, nil
}

// Metadata parses a metadata message, returning a copy of the
// manifest JSON the caller may retain and decode.
func (m *Message) Metadata() ([]byte, error) {
	if m.Type != MsgMetadata {
		return nil, fmt.Errorf("%w: %s is not metadata", ErrMalformedPayload, m.Type)
	}
	if len(m.Payload) == 0 {
		return nil, fmt.Errorf("%w: metadata payload is empty", ErrMalformedPayload)
	}
	return append([]byte(nil), m.Payload...), nil
}

// CheckNoPayload validates that a choke/unchoke/interested-style
// message really carries no payload, per the protocol layout.
func (m *Message) CheckNoPayload() error {
	switch m.Type {
	case MsgChoke, MsgUnchoke, MsgInterested, MsgNotInterested, MsgMetadataRequest:
	default:
		return fmt.Errorf("%w: %s is not a stateless message", ErrMalformedPayload, m.Type)
	}
	if len(m.Payload) != 0 {
		return fmt.Errorf("%w: %s payload is %d bytes, want 0", ErrMalformedPayload, m.Type, len(m.Payload))
	}
	return nil
}
