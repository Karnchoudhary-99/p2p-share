package peer

import (
	"bytes"
	"errors"
	"testing"
)

func TestMetadataMessageRoundTrip(t *testing.T) {
	req := NewMetadataRequest()
	if err := req.CheckNoPayload(); err != nil {
		t.Fatal(err)
	}
	raw, err := req.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err := ReadMessage(bytes.NewReader(raw))
	if err != nil || got.Type != MsgMetadataRequest || len(got.Payload) != 0 {
		t.Fatalf("metadata request round trip = %+v, %v", got, err)
	}

	payload := []byte(`{"name":"hello.txt"}`)
	msg, err := NewMetadata(payload)
	if err != nil {
		t.Fatal(err)
	}
	payload[0] = 'x' // constructor must have copied
	raw, err = msg.Encode()
	if err != nil {
		t.Fatal(err)
	}
	got, err = ReadMessage(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	data, err := got.Metadata()
	if err != nil || string(data) != `{"name":"hello.txt"}` {
		t.Fatalf("metadata = %q, %v", data, err)
	}
	if MsgMetadataRequest.String() != "metadata-request" || MsgMetadata.String() != "metadata" {
		t.Fatal("metadata type names wrong")
	}
}

func TestMetadataPayloadValidation(t *testing.T) {
	if _, err := NewMetadata(nil); !errors.Is(err, ErrMalformedPayload) {
		t.Fatalf("empty metadata err = %v", err)
	}
	if _, err := NewMetadata(make([]byte, MaxPayloadSize+1)); !errors.Is(err, ErrMessageTooLarge) {
		t.Fatalf("oversize metadata err = %v", err)
	}
	for _, m := range []*Message{
		{Type: MsgMetadata},
		{Type: MsgPiece, Payload: []byte("{}")},
	} {
		if _, err := m.Metadata(); !errors.Is(err, ErrMalformedPayload) {
			t.Errorf("%s.Metadata err = %v", m.Type, err)
		}
	}
	// A metadata request carrying a payload is malformed.
	bad := &Message{Type: MsgMetadataRequest, Payload: []byte{1}}
	if err := bad.CheckNoPayload(); !errors.Is(err, ErrMalformedPayload) {
		t.Fatalf("payload on metadata request err = %v", err)
	}
	// The next type past peer-exchange is still unknown on the wire.
	raw := []byte{0, 0, 0, 1, byte(MsgPeerExchange) + 1}
	if _, err := ReadMessage(bytes.NewReader(raw)); !errors.Is(err, ErrUnknownMessageType) {
		t.Fatalf("unknown type err = %v", err)
	}
}
