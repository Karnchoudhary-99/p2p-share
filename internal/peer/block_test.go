package peer

import (
	"bytes"
	"errors"
	"net"
	"testing"
	"time"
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

func TestBlockCapabilityNegotiation(t *testing.T) {
	// Two current peers both advertise and both see the capability.
	a, b := pipePair(t)
	defer a.Close()
	defer b.Close()
	if !a.RemoteSupportsBlocks || !b.RemoteSupportsBlocks {
		t.Error("current peers must see each other's block capability")
	}

	// A legacy peer sends a handshake with zero reserved bytes: the
	// exchange still succeeds, but blocks must not be sent to it.
	root := testRoot(t)
	idNew, _ := NewPeerID()
	idOld, _ := NewPeerID()
	endNew, endOld := net.Pipe()
	defer endOld.Close()
	type result struct {
		conn *Conn
		err  error
	}
	results := make(chan result, 1)
	go func() {
		c, err := ExchangeHandshake(endNew, root, idNew, 5*time.Second)
		results <- result{c, err}
	}()
	// Legacy side: write a bare handshake, then read ours and check
	// the capability bit is the only reserved bit set.
	go func() {
		_ = WriteHandshake(endOld, &Handshake{RootHash: root, PeerID: idOld})
	}()
	ours, err := ReadHandshake(endOld)
	if err != nil {
		t.Fatal(err)
	}
	if !ours.SupportsBlocks() {
		t.Error("our handshake must advertise blocks")
	}
	for i, v := range ours.Reserved {
		want := byte(0)
		if i == 0 {
			want = capabilityBlocks
		}
		if v != want {
			t.Errorf("reserved[%d] = %#x, want %#x", i, v, want)
		}
	}
	r := <-results
	if r.err != nil {
		t.Fatal(r.err)
	}
	defer r.conn.Close()
	if r.conn.RemoteSupportsBlocks {
		t.Error("legacy peer must not be reported block-capable")
	}
}

func TestConnBlockExchange(t *testing.T) {
	a, b := pipePair(t)
	defer a.Close()
	defer b.Close()
	done := make(chan error, 1)
	go func() {
		done <- a.SendBlockRequest(BlockRequest{Index: 2, Begin: 16384, Length: 16384})
	}()
	msg, err := b.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	r, err := msg.BlockRange()
	if err != nil || r != (BlockRequest{2, 16384, 16384}) {
		t.Errorf("request = %+v, %v", r, err)
	}
	go func() { done <- b.SendBlock(2, 16384, []byte("block-data")) }()
	msg, err = a.Recv()
	if err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	index, begin, data, err := msg.BlockData()
	if err != nil || index != 2 || begin != 16384 || string(data) != "block-data" {
		t.Errorf("block = (%d, %d, %q), %v", index, begin, data, err)
	}
}
