package peer

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// MessageType identifies a wire message. Values match the classic
// BitTorrent peer protocol so packet captures stay familiar.
type MessageType byte

const (
	MsgChoke         MessageType = 0 // stop sending requests; pending ones are dropped
	MsgUnchoke       MessageType = 1 // requests will be served again
	MsgInterested    MessageType = 2 // sender wants pieces the receiver holds
	MsgNotInterested MessageType = 3 // sender wants nothing the receiver holds
	MsgHave          MessageType = 4 // sender now holds one more piece (payload: index)
	MsgBitfield      MessageType = 5 // sender's held pieces (payload: packed bits)
	MsgRequest       MessageType = 6 // please send this piece (payload: index)
	MsgPiece         MessageType = 7 // here is a piece (payload: index + data)
	MsgCancel        MessageType = 8 // no longer need a requested piece (payload: index)
	// Types 9-10 are p2p-share extensions (BitTorrent carries
	// metadata in its extension protocol instead). They let a
	// leecher that only has a magnet link fetch the manifest from
	// a peer; the root hash in the handshake pins which manifest
	// is acceptable, so the answer is self-verifying.
	MsgMetadataRequest MessageType = 9  // please send the manifest (no payload)
	MsgMetadata        MessageType = 10 // here is the manifest (payload: manifest JSON)
	MsgPeerExchange    MessageType = 11 // gossip of other peers' listen addresses (payload: length-prefixed host:port strings)
	// Types 12-14 are the block-request extension: a piece is
	// fetched in fixed-size blocks (see block.go) instead of
	// whole, so a partial piece survives a peer leaving and a
	// piece larger than MaxPayloadSize can still be served.
	// They are only sent to peers that advertised the capability
	// in the handshake; older peers keep using request/piece.
	MsgBlockRequest MessageType = 12 // please send one block (payload: index, begin, length)
	MsgBlock        MessageType = 13 // here is one block (payload: index, begin, data)
	MsgBlockCancel  MessageType = 14 // no longer need one block (payload: index, begin, length)
)

// String names the message type for logs.
func (t MessageType) String() string {
	switch t {
	case MsgChoke:
		return "choke"
	case MsgUnchoke:
		return "unchoke"
	case MsgInterested:
		return "interested"
	case MsgNotInterested:
		return "not-interested"
	case MsgHave:
		return "have"
	case MsgBitfield:
		return "bitfield"
	case MsgRequest:
		return "request"
	case MsgPiece:
		return "piece"
	case MsgCancel:
		return "cancel"
	case MsgMetadataRequest:
		return "metadata-request"
	case MsgMetadata:
		return "metadata"
	case MsgPeerExchange:
		return "peer-exchange"
	case MsgBlockRequest:
		return "block-request"
	case MsgBlock:
		return "block"
	case MsgBlockCancel:
		return "block-cancel"
	default:
		return fmt.Sprintf("unknown(%d)", byte(t))
	}
}

// valid reports whether t is a message type this protocol defines.
func (t MessageType) valid() bool { return t <= MsgBlockCancel }

// MaxPayloadSize caps one message's payload. The cap is a memory-safety
// bound checked before allocating: a hostile or buggy peer announcing a
// 4 GiB message must be rejected from its 4-byte prefix alone. At
// 16 MiB it is far above the default 256 KiB piece size, so whole-piece
// messages fit comfortably; manifests with larger pieces are served
// through block requests (block.go) instead of whole.
const MaxPayloadSize = 16 << 20

var (
	// ErrMessageTooLarge means a length prefix (or an outgoing payload)
	// exceeds MaxPayloadSize.
	ErrMessageTooLarge = errors.New("message exceeds maximum payload size")
	// ErrUnknownMessageType means the type byte is not defined here.
	ErrUnknownMessageType = errors.New("unknown message type")
)

// Message is one framed unit after the handshake. On the wire:
//
//	[4-byte big-endian length][1-byte type][payload]
//
// where length counts the type byte plus the payload. A length of zero
// is a keep-alive with no type byte; ReadMessage reports it as
// (nil, nil) and WriteMessage(w, nil) sends one.
type Message struct {
	Type    MessageType
	Payload []byte
}

// Encode serialises the message including its length prefix.
func (m *Message) Encode() ([]byte, error) {
	if m == nil {
		return []byte{0, 0, 0, 0}, nil // keep-alive
	}
	if !m.Type.valid() {
		return nil, fmt.Errorf("%w: %d", ErrUnknownMessageType, byte(m.Type))
	}
	if len(m.Payload) > MaxPayloadSize {
		return nil, fmt.Errorf("%w: %d bytes", ErrMessageTooLarge, len(m.Payload))
	}
	buf := make([]byte, 4+1+len(m.Payload))
	binary.BigEndian.PutUint32(buf, uint32(1+len(m.Payload)))
	buf[4] = byte(m.Type)
	copy(buf[5:], m.Payload)
	return buf, nil
}

// WriteMessage writes one message (or a keep-alive, for nil) to w in a
// single Write so concurrent writers cannot interleave frame bytes as
// long as each call is serialised by the caller (Conn does this).
func WriteMessage(w io.Writer, m *Message) error {
	raw, err := m.Encode()
	if err != nil {
		return err
	}
	_, err = w.Write(raw)
	return err
}

// ReadMessage reads one message from r. It returns (nil, nil) for a
// keep-alive. The announced length is validated before any payload
// allocation, and unknown type bytes are rejected rather than skipped:
// a peer speaking a newer protocol should fail loudly here, not be
// silently misread.
func ReadMessage(r io.Reader) (*Message, error) {
	var prefix [4]byte
	if _, err := io.ReadFull(r, prefix[:]); err != nil {
		return nil, err
	}
	length := binary.BigEndian.Uint32(prefix[:])
	if length == 0 {
		return nil, nil // keep-alive
	}
	if length-1 > MaxPayloadSize {
		return nil, fmt.Errorf("%w: announced %d payload bytes", ErrMessageTooLarge, length-1)
	}
	body := make([]byte, length)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, fmt.Errorf("read message body: %w", err)
	}
	msg := &Message{Type: MessageType(body[0]), Payload: body[1:]}
	if !msg.Type.valid() {
		return nil, fmt.Errorf("%w: %d", ErrUnknownMessageType, body[0])
	}
	return msg, nil
}
