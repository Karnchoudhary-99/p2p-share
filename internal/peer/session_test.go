package peer

import (
	"errors"
	"testing"
)

func mustApply(t *testing.T, s *Session, msg *Message) bool {
	t.Helper()
	changed, err := s.Apply(msg)
	if err != nil {
		t.Fatalf("apply %s: %v", msg.Type, err)
	}
	return changed
}

func TestSessionBitfieldAndHave(t *testing.T) {
	s := NewSession(10)
	if !s.RemoteChoking || s.RemoteCount() != 0 || s.GotBitfield() {
		t.Fatal("session must start choked, empty, without bitfield")
	}
	// Pieces 0, 2, 9 held.
	if !mustApply(t, s, NewBitfield([]byte{0b1010_0000, 0b0100_0000})) {
		t.Fatal("bitfield reported no change")
	}
	if !s.GotBitfield() || s.RemoteCount() != 3 {
		t.Fatalf("count = %d", s.RemoteCount())
	}
	for _, i := range []int{0, 2, 9} {
		if !s.RemoteHas(i) {
			t.Fatalf("piece %d not claimed", i)
		}
	}
	for _, i := range []int{1, 3, 8, -1, 10} {
		if s.RemoteHas(i) {
			t.Fatalf("piece %d wrongly claimed", i)
		}
	}
	have5, _ := NewHave(5)
	if !mustApply(t, s, have5) || s.RemoteCount() != 4 {
		t.Fatal("have 5 not recorded")
	}
	if mustApply(t, s, have5) {
		t.Fatal("duplicate have reported a change")
	}
	if s.RemoteCount() != 4 || s.RemoteComplete() {
		t.Fatalf("count = %d complete = %v", s.RemoteCount(), s.RemoteComplete())
	}
}

func TestSessionHaveBeforeBitfieldIsKept(t *testing.T) {
	s := NewSession(8)
	have7, _ := NewHave(7)
	mustApply(t, s, have7)
	// Bitfield claims only piece 0; the earlier have must survive.
	mustApply(t, s, NewBitfield([]byte{0b1000_0000}))
	if !s.RemoteHas(0) || !s.RemoteHas(7) || s.RemoteCount() != 2 {
		t.Fatalf("count = %d, has0=%v has7=%v", s.RemoteCount(), s.RemoteHas(0), s.RemoteHas(7))
	}
}

func TestSessionRejectsBadStateMessages(t *testing.T) {
	s := NewSession(4)
	mustApply(t, s, NewBitfield([]byte{0b1000_0000}))
	if _, err := s.Apply(NewBitfield([]byte{0})); !errors.Is(err, ErrMalformedPayload) {
		t.Fatalf("second bitfield: err = %v", err)
	}
	have9, _ := NewHave(9)
	if _, err := s.Apply(have9); !errors.Is(err, ErrIndexOutOfRange) {
		t.Fatalf("have out of range: err = %v", err)
	}
	if s.RemoteCount() != 1 {
		t.Fatal("rejected messages changed the session")
	}
	// Non-state messages are routed elsewhere, never swallowed.
	req, _ := NewRequest(0)
	if _, err := s.Apply(req); !errors.Is(err, ErrMalformedPayload) {
		t.Fatalf("request: err = %v", err)
	}
	piece, _ := NewPiece(0, []byte("x"))
	if _, err := s.Apply(piece); !errors.Is(err, ErrMalformedPayload) {
		t.Fatalf("piece: err = %v", err)
	}
	// A stateless message with a payload is malformed.
	bad := &Message{Type: MsgUnchoke, Payload: []byte{1}}
	if _, err := s.Apply(bad); !errors.Is(err, ErrMalformedPayload) {
		t.Fatalf("unchoke with payload: err = %v", err)
	}
	if !s.RemoteChoking {
		t.Fatal("malformed unchoke took effect")
	}
	// A bitfield with spare bits set is rejected whole.
	s2 := NewSession(4)
	if _, err := s2.Apply(NewBitfield([]byte{0b1111_1111})); !errors.Is(err, ErrMalformedPayload) {
		t.Fatalf("spare bits: err = %v", err)
	}
	if s2.RemoteCount() != 0 || s2.GotBitfield() {
		t.Fatal("rejected bitfield was recorded")
	}
}

func TestSessionChokeAndInterest(t *testing.T) {
	s := NewSession(4)
	mustApply(t, s, NewBitfield([]byte{0b1010_0000})) // pieces 0, 2
	missing := []int{0, 1, 2, 3}
	if got := s.Candidates(missing); len(got) != 2 || got[0] != 0 || got[1] != 2 {
		t.Fatalf("candidates = %v", got)
	}
	if s.CanRequest(missing) {
		t.Fatal("can request while choked")
	}
	if !s.UpdateInterest(missing) || !s.AmInterested {
		t.Fatal("interest not raised")
	}
	if s.UpdateInterest(missing) {
		t.Fatal("unchanged interest reported as needing send")
	}
	if !mustApply(t, s, NewUnchoke()) || s.RemoteChoking {
		t.Fatal("unchoke not applied")
	}
	if mustApply(t, s, NewUnchoke()) {
		t.Fatal("duplicate unchoke reported a change")
	}
	if !s.CanRequest(missing) {
		t.Fatal("cannot request after unchoke with candidates")
	}
	if !mustApply(t, s, NewInterested()) || !s.RemoteInterested {
		t.Fatal("interested not applied")
	}
	if !mustApply(t, s, NewNotInterested()) || s.RemoteInterested {
		t.Fatal("not-interested not applied")
	}
	if !mustApply(t, s, NewChoke()) || !s.RemoteChoking || s.CanRequest(missing) {
		t.Fatal("choke not applied")
	}
	// Nothing we miss is held by the peer: interest drops.
	if !s.UpdateInterest([]int{1, 3}) || s.AmInterested {
		t.Fatal("interest not dropped")
	}
}

func TestSessionCompleteAndEmptySwarm(t *testing.T) {
	s := NewSession(3)
	mustApply(t, s, NewBitfield([]byte{0b1110_0000}))
	if !s.RemoteComplete() || s.RemoteCount() != 3 {
		t.Fatal("full bitfield not complete")
	}
	empty := NewSession(0)
	if !empty.RemoteComplete() || empty.RemoteCount() != 0 {
		t.Fatal("empty swarm must be trivially complete")
	}
	if !mustApply(t, empty, NewBitfield(nil)) && empty.GotBitfield() != true {
		t.Fatal("empty bitfield not accepted")
	}
}
