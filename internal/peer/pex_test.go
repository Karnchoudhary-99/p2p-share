package peer

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"testing"
)

func TestPeerExchangeRoundTrip(t *testing.T) {
	msg, err := NewPeerExchange([]string{"127.0.0.1:6881", "Example.COM.:6882", "[::1]:06883"})
	if err != nil {
		t.Fatal(err)
	}
	if msg.Type != MsgPeerExchange || msg.Type.String() != "peer-exchange" {
		t.Fatalf("type = %v", msg.Type)
	}
	got, err := msg.PeerExchange()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"127.0.0.1:6881", "example.com:6882", "[::1]:6883"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("addrs = %v, want %v", got, want)
	}
	// The framed form survives Encode/ReadMessage as a known type.
	raw, err := msg.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := ReadMessage(bytes.NewReader(raw))
	if err != nil || back.Type != MsgPeerExchange {
		t.Fatalf("framed round trip = %v, %v", back, err)
	}
}

func TestPeerExchangeRejectsBadLists(t *testing.T) {
	if _, err := NewPeerExchange(nil); !errors.Is(err, ErrMalformedPayload) {
		t.Fatalf("empty: err = %v", err)
	}
	many := make([]string, MaxPeerExchangeAddrs+1)
	for i := range many {
		many[i] = fmt.Sprintf("127.0.0.1:%d", 10000+i)
	}
	if _, err := NewPeerExchange(many); !errors.Is(err, ErrMalformedPayload) {
		t.Fatalf("over-long: err = %v", err)
	}
	// Duplicates only visible after normalisation still count.
	if _, err := NewPeerExchange([]string{"EXAMPLE.com:6881", "example.com.:06881"}); !errors.Is(err, ErrMalformedPayload) {
		t.Fatalf("duplicate: err = %v", err)
	}
	for _, addr := range []string{
		"", "127.0.0.1", "127.0.0.1:0", "127.0.0.1:65536", "127.0.0.1:http",
		"0.0.0.0:6881", "[::]:6881", ":6881", "exa mple.com:6881",
		"example.com:6881/path", "user@example.com:6881", "-bad.com:6881",
		"bad-.com:6881", "a..b:6881", "127.000.0.1:6881", "999.1.1.1:6881", "[fe80::1%eth0]:6881", "127.0.0.1:-1",
	} {
		if _, err := NormalizePeerAddr(addr); !errors.Is(err, ErrMalformedPayload) {
			t.Fatalf("NormalizePeerAddr(%q): err = %v", addr, err)
		}
		if _, err := NewPeerExchange([]string{addr}); err == nil {
			t.Fatalf("NewPeerExchange accepted %q", addr)
		}
	}
}

func TestPeerExchangeParserRejectsMalformedPayloads(t *testing.T) {
	good, err := NewPeerExchange([]string{"127.0.0.1:6881"})
	if err != nil {
		t.Fatal(err)
	}
	cases := [][]byte{
		{},                  // empty
		{0},                 // zero-length entry
		{20, '1', '2', '7'}, // truncated entry
		append(append([]byte{}, good.Payload...), 3, 'x'),                   // trailing garbage
		{13, '0', '.', '0', '.', '0', '.', '0', ':', '6', '8', '8', '1', 0}, // unspecified + trailing
	}
	// A hand-built duplicate list.
	dup := append(append([]byte{}, good.Payload...), good.Payload...)
	cases = append(cases, dup)
	for _, payload := range cases {
		msg := &Message{Type: MsgPeerExchange, Payload: payload}
		if _, err := msg.PeerExchange(); !errors.Is(err, ErrMalformedPayload) {
			t.Fatalf("payload %v: err = %v", payload, err)
		}
	}
	if _, err := NewChoke().PeerExchange(); !errors.Is(err, ErrMalformedPayload) {
		t.Fatalf("wrong type: err = %v", err)
	}
}

func TestNormalizePeerAddrCanonicalForms(t *testing.T) {
	for in, want := range map[string]string{
		"LOCALHOST:6881":       "localhost:6881",
		"[0:0:0:0:0:0:0:1]:80": "[::1]:80",
		"host-1.example:9":     "host-1.example:9",
	} {
		got, err := NormalizePeerAddr(in)
		if err != nil || got != want {
			t.Fatalf("NormalizePeerAddr(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}
