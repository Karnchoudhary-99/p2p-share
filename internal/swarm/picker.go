// Package swarm is the transfer engine: a Node serves pieces it holds
// to connected peers and downloads the pieces it is missing from them,
// choosing what to request rarest-first so scarce pieces spread through
// the swarm before the peers holding them can disappear.
package swarm

import "math/rand/v2"

// Picker tracks how many connected peers claim each piece (its
// availability) and chooses which piece to request next.
//
// Rarest-first is the classic BitTorrent strategy: always fetch the
// piece fewest peers hold, so a piece held by a single seeder is copied
// early instead of being left until last, when that seeder may be gone.
// Ties are broken at random so every leecher in the swarm does not
// pile onto the same piece at the same time.
//
// Sequential is the opt-in alternative: always fetch the lowest-index
// missing piece, so the start of the file lands first and a download
// can be previewed or streamed while the tail is still arriving. It
// is worse for swarm health — every sequential leecher asks for the
// same pieces in the same order — so it is never the default.
//
// A Picker is not safe for concurrent use; the download loop guards it
// with its own mutex.
// Strategy is the piece-selection policy a Picker applies.
type Strategy int

const (
	// RarestFirst fetches the piece fewest peers hold (the default).
	RarestFirst Strategy = iota
	// Sequential fetches pieces in index order, lowest first.
	Sequential
)

// String names the strategy for logs and CLI output.
func (s Strategy) String() string {
	if s == Sequential {
		return "sequential"
	}
	return "rarest-first"
}

type Picker struct {
	avail    []int
	strategy Strategy
	// intn returns a value in [0, n); injectable so tests can make
	// tie-breaking deterministic.
	intn func(n int) int
}

// NewPicker starts availability tracking for a swarm of numPieces
// pieces, with random tie-breaking.
func NewPicker(numPieces int) *Picker {
	return &Picker{avail: make([]int, numPieces), intn: rand.IntN}
}

// NewPickerWithStrategy is NewPicker with an explicit piece-selection
// strategy. Any value other than Sequential means RarestFirst, so a
// zero-value or unrecognised strategy can never silently change the
// swarm-friendly default.
func NewPickerWithStrategy(numPieces int, strategy Strategy) *Picker {
	p := NewPicker(numPieces)
	if strategy == Sequential {
		p.strategy = Sequential
	}
	return p
}

// Strategy is the piece-selection policy this picker applies.
func (p *Picker) Strategy() Strategy { return p.strategy }

// NewPickerWithRand is NewPicker with a caller-supplied tie-breaker,
// for deterministic tests. A nil intn means random, as in NewPicker.
func NewPickerWithRand(numPieces int, intn func(n int) int) *Picker {
	p := NewPicker(numPieces)
	if intn != nil {
		p.intn = intn
	}
	return p
}

// NumPieces is the swarm size this picker tracks.
func (p *Picker) NumPieces() int { return len(p.avail) }

// Observe records that one more peer claims piece index. Out-of-range
// indexes are ignored: availability is advisory, and a peer claiming a
// piece outside the manifest is rejected at the session layer, not
// here.
func (p *Picker) Observe(index int) {
	if index >= 0 && index < len(p.avail) {
		p.avail[index]++
	}
}

// Forget records that a peer claiming piece index has gone away. The
// count never drops below zero, so a double-forget cannot make a piece
// look rarer than unheld.
func (p *Picker) Forget(index int) {
	if index >= 0 && index < len(p.avail) && p.avail[index] > 0 {
		p.avail[index]--
	}
}

// Availability is how many connected peers claim piece index.
func (p *Picker) Availability(index int) int {
	if index < 0 || index >= len(p.avail) {
		return 0
	}
	return p.avail[index]
}

// Pick chooses the next piece to request from candidates — typically
// the pieces we miss that one peer claims — skipping any index in
// exclude (pieces already in flight from another peer, so the same
// piece is never requested twice at once). Under RarestFirst the
// rarest candidate wins and ties are broken at random; under
// Sequential the lowest candidate index wins and availability is
// ignored (candidates are already only pieces some source claims, so
// an unheld low piece simply is not offered). ok is false when every
// candidate is excluded or out of range.
func (p *Picker) Pick(candidates []int, exclude map[int]bool) (index int, ok bool) {
	if p.strategy == Sequential {
		best := -1
		for _, c := range candidates {
			if c < 0 || c >= len(p.avail) || exclude[c] {
				continue
			}
			if best < 0 || c < best {
				best = c
			}
		}
		if best < 0 {
			return 0, false
		}
		return best, true
	}
	rarest := -1
	var ties []int
	for _, c := range candidates {
		if c < 0 || c >= len(p.avail) || exclude[c] {
			continue
		}
		switch a := p.avail[c]; {
		case rarest < 0 || a < rarest:
			rarest, ties = a, []int{c}
		case a == rarest:
			ties = append(ties, c)
		}
	}
	if len(ties) == 0 {
		return 0, false
	}
	return ties[p.intn(len(ties))], true
}
