package store

// Bitfield packs held-piece flags MSB-first, one bit per piece — the
// compact form peers exchange after the handshake.
func (s *Store) Bitfield() []byte {
	bf := make([]byte, (len(s.m.Pieces)+7)/8)
	for i := range s.m.Pieces {
		if s.Has(i) {
			bf[i/8] |= 1 << (7 - uint(i%8))
		}
	}
	return bf
}

// HasBit reports whether bitfield bf claims piece index. A short or
// malformed bitfield claims nothing.
func HasBit(bf []byte, index int) bool {
	if index < 0 || index/8 >= len(bf) {
		return false
	}
	return bf[index/8]&(1<<(7-uint(index%8))) != 0
}

// MissingFrom lists pieces this store lacks that bf claims to hold —
// the request candidates for that peer.
func (s *Store) MissingFrom(bf []byte) []int {
	var out []int
	for _, i := range s.Missing() {
		if HasBit(bf, i) {
			out = append(out, i)
		}
	}
	return out
}
