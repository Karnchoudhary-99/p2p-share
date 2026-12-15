package peer

import (
	"encoding/binary"
	"fmt"
	"math"
)

// Block-level requests split one piece into fixed-size blocks, the
// way classic BitTorrent does: a leecher asks for (index, begin,
// length) ranges and assembles the piece locally. Two things whole-
// piece requests cannot do become possible: progress inside a piece
// survives the peer that sent it leaving (the next peer is only asked
// for the blocks still missing), and a piece larger than
// MaxPayloadSize can be served at all.
//
// Blocks are an extension, negotiated in the handshake reserved
// bytes (see SupportsBlocks): a peer that did not advertise the
// capability is only ever sent whole-piece request/cancel messages,
// and a block-capable peer still answers whole-piece requests, so
// old and new clients share a swarm.

const (
	// DefaultBlockSize is the block size a downloader asks for
	// unless configured otherwise: small enough that losing a peer
	// mid-piece wastes little, large enough that request overhead
	// stays negligible next to the data.
	DefaultBlockSize = 16 << 10
	// MinBlockSize / MaxBlockLength bound one block request. The
	// maximum is a serving-side safety bound: no single request
	// may ask a peer to put more than this on the wire, however
	// the requester is configured.
	MinBlockSize   = 1 << 10
	MaxBlockLength = 128 << 10
)

// BlockRequest is one (index, begin, length) range inside a piece:
// the payload of block-request and block-cancel messages. Begin is a
// byte offset within the piece, Length a byte count.
type BlockRequest struct {
	Index  int
	Begin  int
	Length int
}

// Validate reports whether the range is well-formed on its own
// (non-negative, representable, length within bounds). Whether it
// lies inside a particular piece is the serving peer's check, since
// only it knows the manifest.
func (r BlockRequest) Validate() error {
	if r.Index < 0 || int64(r.Index) > math.MaxUint32 {
		return fmt.Errorf("%w: %d", ErrIndexOutOfRange, r.Index)
	}
	if r.Begin < 0 || int64(r.Begin) > math.MaxUint32 {
		return fmt.Errorf("%w: block begin %d", ErrMalformedPayload, r.Begin)
	}
	if r.Length <= 0 || r.Length > MaxBlockLength {
		return fmt.Errorf("%w: block length %d, want 1..%d",
			ErrMalformedPayload, r.Length, MaxBlockLength)
	}
	return nil
}

func blockRangeMessage(t MessageType, r BlockRequest) (*Message, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	payload := make([]byte, 12)
	binary.BigEndian.PutUint32(payload[0:4], uint32(r.Index))
	binary.BigEndian.PutUint32(payload[4:8], uint32(r.Begin))
	binary.BigEndian.PutUint32(payload[8:12], uint32(r.Length))
	return &Message{Type: t, Payload: payload}, nil
}

// NewBlockRequest asks the receiver to send one block of a piece.
func NewBlockRequest(r BlockRequest) (*Message, error) {
	return blockRangeMessage(MsgBlockRequest, r)
}

// NewBlockCancel withdraws a previous block request. The block may
// still arrive if it was already in flight; the receiver discards
// blocks it no longer needs.
func NewBlockCancel(r BlockRequest) (*Message, error) {
	return blockRangeMessage(MsgBlockCancel, r)
}

// BlockRange parses the range carried by a block-request or
// block-cancel message.
func (m *Message) BlockRange() (BlockRequest, error) {
	switch m.Type {
	case MsgBlockRequest, MsgBlockCancel:
	default:
		return BlockRequest{}, fmt.Errorf("%w: %s carries no block range",
			ErrMalformedPayload, m.Type)
	}
	if len(m.Payload) != 12 {
		return BlockRequest{}, fmt.Errorf(
			"%w: %s payload is %d bytes, want 12",
			ErrMalformedPayload, m.Type, len(m.Payload))
	}
	r := BlockRequest{
		Index:  int(binary.BigEndian.Uint32(m.Payload[0:4])),
		Begin:  int(binary.BigEndian.Uint32(m.Payload[4:8])),
		Length: int(binary.BigEndian.Uint32(m.Payload[8:12])),
	}
	if err := r.Validate(); err != nil {
		return BlockRequest{}, err
	}
	return r, nil
}

// NewBlock carries one block: 4-byte index, 4-byte begin, then the
// data. The data is copied, as in NewPiece.
func NewBlock(index, begin int, data []byte) (*Message, error) {
	r := BlockRequest{Index: index, Begin: begin, Length: len(data)}
	if err := r.Validate(); err != nil {
		return nil, err
	}
	payload := make([]byte, 8, 8+len(data))
	binary.BigEndian.PutUint32(payload[0:4], uint32(index))
	binary.BigEndian.PutUint32(payload[4:8], uint32(begin))
	payload = append(payload, data...)
	return &Message{Type: MsgBlock, Payload: payload}, nil
}

// BlockData parses a block message into its index, begin offset and
// data. The data aliases the message payload; copy it before
// retaining it. Whether the block belongs in the piece — right
// offset, right length for that offset, eventually the right hash —
// is the receiver's check; this only enforces the wire shape.
func (m *Message) BlockData() (index, begin int, data []byte, err error) {
	if m.Type != MsgBlock {
		return 0, 0, nil, fmt.Errorf("%w: %s is not a block",
			ErrMalformedPayload, m.Type)
	}
	if len(m.Payload) < 8 {
		return 0, 0, nil, fmt.Errorf(
			"%w: block payload is %d bytes, want at least 8",
			ErrMalformedPayload, len(m.Payload))
	}
	index = int(binary.BigEndian.Uint32(m.Payload[0:4]))
	begin = int(binary.BigEndian.Uint32(m.Payload[4:8]))
	data = m.Payload[8:]
	if err := (BlockRequest{Index: index, Begin: begin, Length: len(data)}).Validate(); err != nil {
		return 0, 0, nil, err
	}
	return index, begin, data, nil
}
