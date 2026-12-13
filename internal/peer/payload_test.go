package peer

import (
	"bytes"
	"errors"
	"testing"
)

func TestIndexMessagesRoundTrip(t *testing.T) {
	for _, build := range []func(int) (*Message, error){NewHave, NewRequest, NewCancel} {
		for _, index := range []int{0, 1, 255, 65536} {
			msg, err := build(index)
			if err != nil {
				t.Fatal(err)
			}
			got, err := msg.Index()
			if err != nil || got != index {
				t.Fatalf("%s index = %d, %v; want %d", msg.Type, got, err, index)
			}
		}
		if _, err := build(-1); !errors.Is(err, ErrIndexOutOfRange) {
			t.Fatalf("negative index: err = %v", err)
		}
	}
}

func TestIndexRejectsWrongShape(t *testing.T) {
	for _, msg := range []*Message{
		{Type: MsgHave}, // no payload
		{Type: MsgRequest, Payload: []byte{0, 0, 1}},      // short
		{Type: MsgCancel, Payload: []byte{0, 0, 0, 1, 0}}, // long
		{Type: MsgChoke, Payload: []byte{0, 0, 0, 1}},     // wrong type
		{Type: MsgPiece, Payload: []byte{0, 0, 0, 1}},     // wrong type
	} {
		if _, err := msg.Index(); !errors.Is(err, ErrMalformedPayload) {
			t.Fatalf("%s payload %v: err = %v", msg.Type, msg.Payload, err)
		}
	}
}

func TestPieceMessageRoundTripAndCopy(t *testing.T) {
	data := []byte("hello piece")
	msg, err := NewPiece(3, data)
	if err != nil {
		t.Fatal(err)
	}
	data[0] = 'H' // mutating the source must not corrupt the message
	index, got, err := msg.PieceData()
	if err != nil || index != 3 || !bytes.Equal(got, []byte("hello piece")) {
		t.Fatalf("piece = (%d, %q, %v)", index, got, err)
	}
	if _, err := NewPiece(-2, data); !errors.Is(err, ErrIndexOutOfRange) {
		t.Fatalf("err = %v", err)
	}
	short := &Message{Type: MsgPiece, Payload: []byte{0, 0}}
	if _, _, err := short.PieceData(); !errors.Is(err, ErrMalformedPayload) {
		t.Fatalf("err = %v", err)
	}
	if _, _, err := NewChoke().PieceData(); !errors.Is(err, ErrMalformedPayload) {
		t.Fatalf("err = %v", err)
	}
	empty, err := NewPiece(0, nil) // shape-valid; hash check rejects it later
	if err != nil {
		t.Fatal(err)
	}
	if _, got, err := empty.PieceData(); err != nil || len(got) != 0 {
		t.Fatalf("empty piece = (%q, %v)", got, err)
	}
}

func TestBitfieldValidation(t *testing.T) {
	if BitfieldLength(0) != 0 || BitfieldLength(1) != 1 || BitfieldLength(8) != 1 || BitfieldLength(9) != 2 {
		t.Fatal("wrong bitfield lengths")
	}
	good := NewBitfield([]byte{0b1010_0000})
	bf, err := good.Bitfield(4)
	if err != nil {
		t.Fatal(err)
	}
	bf[0] = 0 // returned copy must be independent
	if good.Payload[0] == 0 {
		t.Fatal("Bitfield returned an alias, not a copy")
	}
	for _, tc := range []struct {
		payload   []byte
		numPieces int
	}{
		{[]byte{0b1010_0000, 0}, 4}, // too long
		{[]byte{}, 4},               // too short
		{[]byte{0b1010_0001}, 4},    // spare bit set
		{[]byte{0xFF}, 7},           // spare bit set at the boundary
		{[]byte{0x80}, 0},           // no pieces, but bytes sent
	} {
		if err := ValidateBitfield(tc.payload, tc.numPieces); !errors.Is(err, ErrMalformedPayload) {
			t.Fatalf("payload %08b for %d pieces: err = %v", tc.payload, tc.numPieces, err)
		}
	}
	if err := ValidateBitfield([]byte{0xFF}, 8); err != nil {
		t.Fatalf("full byte for 8 pieces rejected: %v", err)
	}
	if _, err := NewChoke().Bitfield(8); !errors.Is(err, ErrMalformedPayload) {
		t.Fatalf("err = %v", err)
	}
	// Constructor copies its input.
	src := []byte{0x80}
	msg := NewBitfield(src)
	src[0] = 0
	if msg.Payload[0] != 0x80 {
		t.Fatal("NewBitfield aliased its input")
	}
}

func TestStatelessMessages(t *testing.T) {
	for _, msg := range []*Message{NewChoke(), NewUnchoke(), NewInterested(), NewNotInterested()} {
		if err := msg.CheckNoPayload(); err != nil {
			t.Fatalf("%s: %v", msg.Type, err)
		}
		msg.Payload = []byte{1}
		if err := msg.CheckNoPayload(); !errors.Is(err, ErrMalformedPayload) {
			t.Fatalf("%s with payload: err = %v", msg.Type, err)
		}
	}
	have, _ := NewHave(0)
	if err := have.CheckNoPayload(); !errors.Is(err, ErrMalformedPayload) {
		t.Fatalf("have: err = %v", err)
	}
}
