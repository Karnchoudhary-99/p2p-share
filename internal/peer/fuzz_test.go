package peer

import (
	"bytes"
	"testing"
)

// FuzzReadMessage feeds arbitrary wire bytes to the message reader —
// exactly what a hostile or buggy peer can send. It must never
// panic; a message it accepts must re-encode and re-read identically,
// and every payload accessor must reject or parse it without
// panicking, since the swarm calls them on whatever arrived.
func FuzzReadMessage(f *testing.F) {
	seeds := []*Message{
		NewChoke(), NewUnchoke(), NewInterested(), NewNotInterested(),
		NewMetadataRequest(),
	}
	if m, err := NewHave(3); err == nil {
		seeds = append(seeds, m)
	}
	if m, err := NewPiece(1, []byte("piece-bytes")); err == nil {
		seeds = append(seeds, m)
	}
	if m, err := NewBlock(2, 16384, []byte("block")); err == nil {
		seeds = append(seeds, m)
	}
	if m, err := NewPeerExchange([]string{"127.0.0.1:6881"}); err == nil {
		seeds = append(seeds, m)
	}
	seeds = append(seeds, NewBitfield([]byte{0b10100000}))
	for _, m := range seeds {
		if raw, err := m.Encode(); err == nil {
			f.Add(raw)
		}
	}
	f.Add([]byte{0, 0, 0, 0})            // keep-alive
	f.Add([]byte{0, 0, 0, 1, 99})        // unknown type
	f.Add([]byte{255, 255, 255, 255, 7}) // absurd length
	f.Add([]byte{0, 0, 0, 5, 4, 0, 0})   // truncated have
	f.Fuzz(func(t *testing.T, data []byte) {
		msg, err := ReadMessage(bytes.NewReader(data))
		if err != nil || msg == nil {
			return
		}
		// Payload accessors run on untrusted payloads in the swarm;
		// each must error cleanly rather than panic or slice blind.
		_, _ = msg.Index()
		_, _, _ = msg.PieceData()
		_, _ = msg.BlockRange()
		_, _, _, _ = msg.BlockData()
		_, _ = msg.Bitfield(8)
		_, _ = msg.Metadata()
		_, _ = msg.PeerExchange()
		_ = msg.CheckNoPayload()

		raw, err := msg.Encode()
		if err != nil {
			t.Fatalf("Encode of a read message failed: %v", err)
		}
		again, err := ReadMessage(bytes.NewReader(raw))
		if err != nil || again == nil {
			t.Fatalf("re-read of encoded message: msg=%v err=%v", again, err)
		}
		if again.Type != msg.Type || !bytes.Equal(again.Payload, msg.Payload) {
			t.Fatalf("round trip changed message: %v %q -> %v %q",
				msg.Type, msg.Payload, again.Type, again.Payload)
		}
	})
}
