package swarm

import (
	"fmt"

	"github.com/Karnchoudhary-99/p2p-share/internal/peer"
)

// partialPiece assembles one piece from blocks. It lives on the
// download, not on a peer connection: when the peer that sent some
// blocks chokes, disconnects or times out, the blocks already here
// stay, and the next peer is asked only for the ones still missing.
// That is the whole point of block requests — whole-piece requests
// throw away all progress inside a piece when a peer leaves.
//
// A partial is only ever created for a piece some peer has claimed
// (an in-flight request), so the number of partials — and therefore
// assembly memory — is bounded by the request pipeline, not by the
// file size. A peer cannot force allocations for pieces nobody
// asked it for: unsolicited blocks are ignored.
type partialPiece struct {
	index     int
	buf       []byte
	blockSize int
	have      []bool // per block
	received  int    // blocks present
	// contributors sent at least one accepted block. If the
	// assembled piece fails its hash and there is exactly one
	// contributor, that peer is provably corrupt and is dropped,
	// like a corrupt whole piece. With several contributors the
	// bad block cannot be attributed, so the partial is discarded
	// and the piece re-fetched without punishing anyone.
	contributors map[*dlPeer]bool
}

func newPartialPiece(index, pieceLen, blockSize int) *partialPiece {
	n := (pieceLen + blockSize - 1) / blockSize
	return &partialPiece{
		index:        index,
		buf:          make([]byte, pieceLen),
		blockSize:    blockSize,
		have:         make([]bool, n),
		contributors: make(map[*dlPeer]bool),
	}
}

// blockRange is the (begin, length) of block i; the last block of a
// piece may be short.
func (p *partialPiece) blockRange(i int) (begin, length int) {
	begin = i * p.blockSize
	length = p.blockSize
	if begin+length > len(p.buf) {
		length = len(p.buf) - begin
	}
	return begin, length
}

// missing lists the block requests still needed to complete the
// piece, in order.
func (p *partialPiece) missing() []peer.BlockRequest {
	var out []peer.BlockRequest
	for i, held := range p.have {
		if held {
			continue
		}
		begin, length := p.blockRange(i)
		out = append(out, peer.BlockRequest{Index: p.index, Begin: begin, Length: length})
	}
	return out
}

func (p *partialPiece) complete() bool { return p.received == len(p.have) }

// add folds one received block into the assembly. It reports whether
// the block was new (a duplicate changes nothing and must not be
// charged download budget twice) and whether the piece is now
// complete. A block that does not line up with the block grid —
// unaligned begin, wrong length for its offset, past the end of the
// piece — is a protocol violation by the sender, reported as an
// error so the caller can drop it: an honest peer only ever sends
// exactly what was requested.
func (p *partialPiece) add(begin int, data []byte, from *dlPeer) (added, complete bool, err error) {
	if begin < 0 || begin >= len(p.buf) || begin%p.blockSize != 0 {
		return false, false, fmt.Errorf(
			"block begin %d does not line up with %d-byte blocks of piece %d (%d bytes)",
			begin, p.blockSize, p.index, len(p.buf))
	}
	i := begin / p.blockSize
	_, want := p.blockRange(i)
	if len(data) != want {
		return false, false, fmt.Errorf(
			"block at %d of piece %d is %d bytes, want %d",
			begin, p.index, len(data), want)
	}
	if p.have[i] {
		return false, p.complete(), nil
	}
	copy(p.buf[begin:], data)
	p.have[i] = true
	p.received++
	if from != nil {
		p.contributors[from] = true
	}
	return true, p.complete(), nil
}

// soleContributor is the only peer that sent accepted blocks, or nil
// when zero or several did.
func (p *partialPiece) soleContributor() *dlPeer {
	if len(p.contributors) != 1 {
		return nil
	}
	for q := range p.contributors {
		return q
	}
	return nil
}

// blockRequestsFor lists every block of a piece, for a fresh request
// with no partial progress.
func blockRequestsFor(index, pieceLen, blockSize int) []peer.BlockRequest {
	return newPartialPiece(index, pieceLen, blockSize).missing()
}

// normaliseBlockSize clamps a configured block size to the protocol
// bounds; zero means the default.
func normaliseBlockSize(n int) int {
	if n <= 0 {
		return peer.DefaultBlockSize
	}
	if n < peer.MinBlockSize {
		return peer.MinBlockSize
	}
	if n > peer.MaxBlockLength {
		return peer.MaxBlockLength
	}
	return n
}
