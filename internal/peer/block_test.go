package peer

import (
	"bytes"
	"errors"
	"testing"
)

func TestBlockRangeRoundTrip(t *testing.T) {
	want := BlockRequest{Index: 7, Begin: 16384, Length: DefaultBlockSize}
	for _, make := range []func(BlockRequest) (*Message, error){
		NewBlockRequest, NewBlockCancel,
	} {
		msg, err := make(want)
		if err != nil {
			t.Fatal(err)
		}
		raw, err := msg.Encode()
		if err != nil {
			t.Fatal(err)
		}
		got, err := ReadMessage(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}
		r, err := got.BlockRange()
		if err != nil {
			t.Fatal(err)
		}
		if r != want {
			t.Errorf("range = %+v, want %+v", r, want)
		}
	}
}

func TestBlockDataRoundTripAndCopy(t *testing.T) {
	data := []byte("hello block")
	msg, err := NewBlock(3, 32768, data)
	if err != nil {
		t.Fatal(err)
	}
	data[0] = 'H' // mutating the caller's buffer must not corrupt the message
	index, begin, got, err := msg.BlockData()
	if err != nil {
		t.Fatal(err)
	}
	if index != 3 || begin != 32768 || string(got) != "hello block" {
		t.Errorf("block = (%d, %d, %q)", index, begin, got)
	}
}

func TestBlockConstructorsRejectBadRanges(t *testing.T) {
	bad := []BlockRequest{
		{Index: -1, Begin: 0, Length: 1},
		{Index: 0, Begin: -1, Length: 1},
		{Index: 0, Begin: 0, Length: 0},
		{Index: 0, Begin: 0, Length: -5},
		{Index: 0, Begin: 0, Length: MaxBlockLength + 1},
	}
	for _, r := range bad {
		if _, err := NewBlockRequest(r); err == nil {
			t.Errorf("NewBlockRequest(%+v) succeeded", r)
		}
		if _, err := NewBlockCancel(r); err == nil {
			t.Errorf("NewBlockCancel(%+v) succeeded", r)
		}
	}
	if _, err := NewBlock(0, 0, nil); err == nil {
		t.Error("NewBlock with empty data succeeded")
	}
	if _, err := NewBlock(0, 0, make([]byte, MaxBlockLength+1)); err == nil {
		t.Error("NewBlock over MaxBlockLength succeeded")
	}
	// The maximum itself is legal.
	if _, err := NewBlockRequest(BlockRequest{0, 0, MaxBlockLength}); err != nil {
		t.Errorf("max-length block request rejected: %v", err)
	}
}

func TestBlockParsersRejectMalformed(t *testing.T) {
	// Wrong payload length.
	short := &Message{Type: MsgBlockRequest, Payload: []byte{0, 0, 0, 1}}
	if _, err := short.BlockRange(); !errors.Is(err, ErrMalformedPayload) {
		t.Errorf("short range err = %v", err)
	}
	// Zero length on the wire.
	zero := &Message{Type: MsgBlockCancel, Payload: make([]byte, 12)}
	if _, err := zero.BlockRange(); !errors.Is(err, ErrMalformedPayload) {
		t.Errorf("zero-length range err = %v", err)
	}
	// Over-max length on the wire.
	over, _ := NewBlockRequest(BlockRequest{0, 0, MaxBlockLength})
	over.Payload[8] = 0xff
	if _, err := over.BlockRange(); !errors.Is(err, ErrMalformedPayload) {
		t.Errorf("over-max range err = %v", err)
	}
	// Block with no data, and parsers on the wrong type.
	empty := &Message{Type: MsgBlock, Payload: make([]byte, 8)}
	if _, _, _, err := empty.BlockData(); !errors.Is(err, ErrMalformedPayload) {
		t.Errorf("empty block err = %v", err)
	}
	have, _ := NewHave(1)
	if _, err := have.BlockRange(); err == nil {
		t.Error("BlockRange on have succeeded")
	}
	if _, _, _, err := have.BlockData(); err == nil {
		t.Error("BlockData on have succeeded")
	}
}

func TestBlockMessageTypeNames(t *testing.T) {
	for typ, want := range map[MessageType]string{
		MsgBlockRequest: "block-request",
		MsgBlock:        "block",
		MsgBlockCancel:  "block-cancel",
	} {
		if got := typ.String(); got != want {
			t.Errorf("%d String() = %q, want %q", byte(typ), got, want)
		}
		if !typ.valid() {
			t.Errorf("%s not valid", want)
		}
	}
	if MessageType(15).valid() {
		t.Error("type 15 must stay unknown")
	}
}
