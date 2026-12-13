package swarm

import (
	"math/rand"
	"sort"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/peer"
)

// ChokeConfig tunes the tit-for-tat choking policy. The zero value
// is usable: every field falls back to its default, which follows
// classic BitTorrent practice.
type ChokeConfig struct {
	// Slots is how many interested peers are unchoked at once on
	// merit. Default 4.
	Slots int
	// RechokeInterval is how often merit slots are re-ranked.
	// Default 10s.
	RechokeInterval time.Duration
	// OptimisticInterval is how long one extra, randomly chosen
	// choked peer stays unchoked so newcomers can prove themselves
	// and better peers can be discovered. Default 30s.
	OptimisticInterval time.Duration
	// RateWindow is the trailing window peer throughput is averaged
	// over for ranking — two rechoke rounds by default, so one
	// quiet round does not cost a good peer its slot. Default 20s.
	RateWindow time.Duration
}

func (c ChokeConfig) withDefaults() ChokeConfig {
	if c.Slots <= 0 {
		c.Slots = 4
	}
	if c.RechokeInterval <= 0 {
		c.RechokeInterval = 10 * time.Second
	}
	if c.OptimisticInterval <= 0 {
		c.OptimisticInterval = 30 * time.Second
	}
	if c.RateWindow <= 0 {
		c.RateWindow = 20 * time.Second
	}
	return c
}

// chokeCandidate is one connection as the choker sees it at decision
// time. Rate is the throughput that earns an unchoke: bytes received
// from the peer while we are still downloading (tit-for-tat — peers
// that upload to us get served), or bytes sent to the peer once we
// hold the whole file and have nothing to gain (a seeder favours the
// fastest downloaders, which spreads pieces into the swarm quickest).
// The Node picks which rate to report; the policy only ranks.
type chokeCandidate struct {
	conn       *peer.Conn
	interested bool
	unchoked   bool
	rate       float64
}

// choker is the stateful part of the policy: who currently holds the
// optimistic slot and since when. Guarded by the Node's mutex.
type choker struct {
	cfg             ChokeConfig
	rand            *rand.Rand
	optimistic      *peer.Conn
	optimisticSince time.Time
}

func newChoker(cfg ChokeConfig) *choker {
	return &choker{
		cfg:  cfg.withDefaults(),
		rand: rand.New(rand.NewSource(time.Now().UnixNano())),
	}
}

// decide returns the set of connections that should be unchoked now.
// Only interested peers are eligible — unchoking a peer that wants
// nothing wastes a slot. Merit slots go to the highest rates; ties
// favour peers already unchoked, so equal peers do not flap on every
// round. One further choked-but-interested peer holds the optimistic
// slot for OptimisticInterval at a time.
func (ch *choker) decide(now time.Time, cands []chokeCandidate) map[*peer.Conn]bool {
	eligible := make([]chokeCandidate, 0, len(cands))
	for _, c := range cands {
		if c.interested {
			eligible = append(eligible, c)
		}
	}
	sort.SliceStable(eligible, func(i, j int) bool {
		if eligible[i].rate != eligible[j].rate {
			return eligible[i].rate > eligible[j].rate
		}
		return eligible[i].unchoked && !eligible[j].unchoked
	})

	unchoke := make(map[*peer.Conn]bool, len(eligible))
	for i, c := range eligible {
		if i < ch.cfg.Slots {
			unchoke[c.conn] = true
		}
	}

	// Optimistic slot: keep the incumbent while it is still
	// interested, still needs the slot (has not earned a merit one),
	// and its tenure has not expired; otherwise rotate to a random
	// choked interested peer. With no choked peers there is nothing
	// to discover, so the slot sits empty.
	var choked []chokeCandidate
	incumbentOK := false
	for _, c := range eligible {
		if unchoke[c.conn] {
			continue
		}
		choked = append(choked, c)
		if c.conn == ch.optimistic {
			incumbentOK = now.Sub(ch.optimisticSince) < ch.cfg.OptimisticInterval
		}
	}
	switch {
	case len(choked) == 0:
		ch.optimistic = nil
	case incumbentOK:
		unchoke[ch.optimistic] = true
	default:
		pick := choked[ch.rand.Intn(len(choked))]
		ch.optimistic = pick.conn
		ch.optimisticSince = now
		unchoke[pick.conn] = true
	}
	return unchoke
}
