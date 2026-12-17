package swarm

// Progress is a snapshot of one Download's wanted set: how many
// wanted pieces are held, and how many wanted bytes that is. Bytes
// are counted from the manifest's per-piece lengths, so the short
// final piece and a selective download's subset both report exact
// byte counts rather than pieces-times-piece-size estimates.
type Progress struct {
	// Have and Total are wanted piece counts.
	Have  int
	Total int
	// BytesHave and BytesTotal are the same counts in bytes.
	BytesHave  int64
	BytesTotal int64
}

// Percent is byte progress toward the wanted set, 0-100. An empty
// wanted set (nothing to fetch) is 100, not a division by zero.
func (p Progress) Percent() float64 {
	if p.BytesTotal <= 0 {
		return 100
	}
	pct := float64(p.BytesHave) * 100 / float64(p.BytesTotal)
	if pct < 0 {
		return 0
	}
	if pct > 100 {
		return 100
	}
	return pct
}

// Complete reports whether every wanted piece is held.
func (p Progress) Complete() bool { return p.Have >= p.Total }

// BytesMissing is how many wanted bytes are still to fetch.
func (p Progress) BytesMissing() int64 {
	if missing := p.BytesTotal - p.BytesHave; missing > 0 {
		return missing
	}
	return 0
}
