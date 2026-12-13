package peer

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

func TestMessageRoundTrip(t *testing.T) {
	msgs := []*Message{
		{Type: MsgChoke},
		{Type: MsgUnchoke},
		{Type: MsgInterested},
		{Type: MsgNotInterested},
		{Type: MsgHave, Payload: []byte{0, 0, 0, 7}},
		{Type: MsgBitfield, Payload: []byte{0b1010_0000}},
		{Type: MsgRequest, Payload: []byte{0, 0, 1, 0}},
		{Type: MsgPiece, Payload: append([]byte{0, 0, 0, 3}, []byte("piece-bytes")...)},
		{Type: MsgCancel, Payload: []byte{0, 0, 0, 9}},
	}
	var buf bytes.Buffer
	for _, m := range msgs {
		if err := WriteMessage(&buf, m); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range msgs {
		got, err := ReadMessage(&buf)
		if err != nil {
			t.Fatal(err)
		}
		if got.Type != want.Type || !bytes.Equal(got.Payload, want.Payload) {
			t.Fatalf("got %s %v, want %s %v", got.Type, got.Payload, want.Type, want.Payload)
		}
	}
	if buf.Len() != 0 {
		t.Fatalf("%d unread bytes left", buf.Len())
	}
}

func TestKeepAlive(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteMessage(&buf, nil); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf.Bytes(), []byte{0, 0, 0, 0}) {
		t.Fatalf("keep-alive encoded as %v", buf.Bytes())
	}
	msg, err := ReadMessage(&buf)
	if msg != nil || err != nil {
		t.Fatalf("keep-alive read as (%v, %v)", msg, err)
	}
}

func TestReadMessageRejectsOversizeBeforeAllocating(t *testing.T) {
	// Announce a huge payload but send nothing after the prefix: the
	// reader must fail on size, not block or allocate waiting for a body.
	var prefix [4]byte
	binary.BigEndian.PutUint32(prefix[:], MaxPayloadSize+2)
	if _, err := ReadMessage(bytes.NewReader(prefix[:])); !errors.Is(err, ErrMessageTooLarge) {
		t.Fatalf("err = %v", err)
	}
	binary.BigEndian.PutUint32(prefix[:], 0xFFFF_FFFF)
	if _, err := ReadMessage(bytes.NewReader(prefix[:])); !errors.Is(err, ErrMessageTooLarge) {
		t.Fatalf("err = %v", err)
	}
}

func TestWriteMessageRejectsOversizeAndUnknownType(t *testing.T) {
	big := &Message{Type: MsgPiece, Payload: make([]byte, MaxPayloadSize+1)}
	if err := WriteMessage(io.Discard, big); !errors.Is(err, ErrMessageTooLarge) {
		t.Fatalf("err = %v", err)
	}
	bad := &Message{Type: MessageType(99)}
	if err := WriteMessage(io.Discard, bad); !errors.Is(err, ErrUnknownMessageType) {
		t.Fatalf("err = %v", err)
	}
}

func TestReadMessageRejectsUnknownTypeAndTruncation(t *testing.T) {
	var buf bytes.Buffer
	buf.Write([]byte{0, 0, 0, 1, 42}) // length 1, unknown type 42
	if _, err := ReadMessage(&buf); !errors.Is(err, ErrUnknownMessageType) {
		t.Fatalf("err = %v", err)
	}
	truncated := []byte{0, 0, 0, 10, byte(MsgPiece), 1, 2} // body short
	if _, err := ReadMessage(bytes.NewReader(truncated)); err == nil {
		t.Fatal("truncated body accepted")
	}
	if _, err := ReadMessage(bytes.NewReader(nil)); !errors.Is(err, io.EOF) {
		t.Fatalf("empty stream: err = %v", err)
	}
	if _, err := ReadMessage(bytes.NewReader([]byte{0, 0})); err == nil {
		t.Fatal("truncated prefix accepted")
	}
}

func TestMessageTypeNames(t *testing.T) {
	names := map[MessageType]string{
		MsgChoke: "choke", MsgUnchoke: "unchoke", MsgInterested: "interested",
		MsgNotInterested: "not-interested", MsgHave: "have", MsgBitfield: "bitfield",
		MsgRequest: "request", MsgPiece: "piece", MsgCancel: "cancel",
	}
	for typ, want := range names {
		if got := typ.String(); got != want {
			t.Fatalf("type %d named %q, want %q", byte(typ), got, want)
		}
	}
	if got := MessageType(200).String(); got != "unknown(200)" {
		t.Fatalf("unknown type named %q", got)
	}
}
