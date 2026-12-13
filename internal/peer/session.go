package peer

import (
	"fmt"

	"github.com/Karnchoudhary-99/p2p-share/internal/store"
)

// Session tracks what one remote peer has told us and the choke /
// interest state of the connection, applying incoming state messages
// one at a time. It is the bookkeeping the seeder/leecher loop will
// drive: which pieces can be requested from this peer, and whether it
// is currently willing to serve them.
//
// Session is not safe for concurrent use; the connection's single
// receive goroutine owns it, matching Conn.Recv's contract.
type Session struct {
	numPieces int

	// remote is the peer's claimed bitfield, updated by have messages.
	// It starts empty: a peer that never sends a bitfield claims
	// nothing until its first have.
	remote      []byte
	gotBitfield bool
	remoteCount int
	// RemoteChoking is true until the peer unchokes us; the protocol
	// starts choked, so requests before an unchoke are a violation
	// the serving side may simply ignore.
	RemoteChoking bool
	// RemoteInterested says the peer wants pieces we hold.
	RemoteInterested bool
	// AmInterested is our last announced interest in the peer.
	AmInterested bool
}

// NewSession starts state tracking for a swarm of numPieces pieces.
func NewSession(numPieces int) *Session {
	return &Session{
		numPieces:     numPieces,
		remote:        make([]byte, BitfieldLength(numPieces)),
		RemoteChoking: true,
	}
}

// NumPieces is the swarm size this session validates against.
func (s *Session) NumPieces() int { return s.numPieces }

// Apply folds one incoming state message (bitfield, have, choke,
// unchoke, interested, not-interested) into the session and reports
// whether anything actually changed — a duplicate have or a repeated
// choke changes nothing, and callers use that to avoid waking the
// request loop for no reason.
//
// Request, piece and cancel messages are not state; Apply rejects
// them so the connection loop routes them to their handlers instead
// of silently dropping them here. A malformed or out-of-range message
// returns an error and leaves the session untouched: the caller
// should drop the connection, since the peer's claims can no longer
// be trusted.
func (s *Session) Apply(msg *Message) (changed bool, err error) {
	switch msg.Type {
	case MsgBitfield:
		if s.gotBitfield {
			return false, fmt.Errorf("%w: second bitfield from peer", ErrMalformedPayload)
		}
		bf, err := msg.Bitfield(s.numPieces)
		if err != nil {
			return false, err
		}
		// Haves that arrived before the bitfield are already in
		// s.remote; merge rather than overwrite so an early have is
		// never un-claimed by a bitfield that raced it.
		for i := range bf {
			merged := bf[i] | s.remote[i]
			if merged != s.remote[i] {
				changed = true
			}
			s.remote[i] = merged
		}
		s.gotBitfield = true
		s.recount()
		return changed, nil

	case MsgHave:
		index, err := msg.Index()
		if err != nil {
			return false, err
		}
		if index >= s.numPieces {
			return false, fmt.Errorf("%w: have %d in a %d-piece swarm", ErrIndexOutOfRange, index, s.numPieces)
		}
		if store.HasBit(s.remote, index) {
			return false, nil // duplicate have: no news
		}
		s.remote[index/8] |= 1 << (7 - uint(index%8))
		s.remoteCount++
		return true, nil

	case MsgChoke, MsgUnchoke, MsgInterested, MsgNotInterested:
		if err := msg.CheckNoPayload(); err != nil {
			return false, err
		}
		switch msg.Type {
		case MsgChoke:
			changed = !s.RemoteChoking
			s.RemoteChoking = true
		case MsgUnchoke:
			changed = s.RemoteChoking
			s.RemoteChoking = false
		case MsgInterested:
			changed = !s.RemoteInterested
			s.RemoteInterested = true
		case MsgNotInterested:
			changed = s.RemoteInterested
			s.RemoteInterested = false
		}
		return changed, nil

	default:
		return false, fmt.Errorf("%w: %s is not a state message", ErrMalformedPayload, msg.Type)
	}
}

func (s *Session) recount() {
	s.remoteCount = 0
	for i := 0; i < s.numPieces; i++ {
		if store.HasBit(s.remote, i) {
			s.remoteCount++
		}
	}
}

// RemoteHas reports whether the peer claims to hold piece index.
func (s *Session) RemoteHas(index int) bool {
	if index < 0 || index >= s.numPieces {
		return false
	}
	return store.HasBit(s.remote, index)
}

// RemoteCount is how many pieces the peer claims to hold.
func (s *Session) RemoteCount() int { return s.remoteCount }

// RemoteComplete reports whether the peer claims every piece (a
// seeder). An empty swarm is trivially complete.
func (s *Session) RemoteComplete() bool { return s.remoteCount == s.numPieces }

// GotBitfield reports whether the peer sent its initial bitfield.
func (s *Session) GotBitfield() bool { return s.gotBitfield }

// Candidates filters our missing pieces down to those this peer
// claims to hold — the requestable set for this connection, in the
// order given (rarest-first ordering is the picker's job, applied
// before or after this filter).
func (s *Session) Candidates(missing []int) []int {
	var out []int
	for _, index := range missing {
		if s.RemoteHas(index) {
			out = append(out, index)
		}
	}
	return out
}

// UpdateInterest recomputes whether we are interested in this peer
// given the pieces we still miss, records it, and reports whether the
// announced state needs to change on the wire.
func (s *Session) UpdateInterest(missing []int) (needsSend bool) {
	interested := len(s.Candidates(missing)) > 0
	needsSend = interested != s.AmInterested
	s.AmInterested = interested
	return needsSend
}

// CanRequest reports whether requests to this peer make sense right
// now: it has unchoked us and holds at least one piece we miss.
func (s *Session) CanRequest(missing []int) bool {
	return !s.RemoteChoking && len(s.Candidates(missing)) > 0
}
