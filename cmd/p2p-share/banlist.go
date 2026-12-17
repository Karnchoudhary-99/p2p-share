package main

import (
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/swarm"
)

// banFlag carries the -ban-corrupt duration shared by seed and
// get: how long an address caught sending a piece that fails
// its hash stays refused, in both directions, before the
// handshake (see docs/peer-bans.md). Banning is on by default —
// proof of corruption needs no operator decision — and 0 turns
// it off for operators who would rather only drop the
// connection (for example behind a shared NAT address where
// the collateral matters more than the wasted bandwidth).
type banFlag struct {
	duration *time.Duration
}

func registerBanFlag(fs *flag.FlagSet) *banFlag {
	return &banFlag{
		duration: fs.Duration("ban-corrupt", swarm.DefaultBanDuration,
			"ban an address caught sending corrupt pieces for this long (0 disables banning; the connection is still dropped)"),
	}
}

// check rejects a negative duration at startup, before any
// import, listen or dial.
func (f *banFlag) check() error {
	if *f.duration < 0 {
		return fmt.Errorf("-ban-corrupt must not be negative (0 disables banning)")
	}
	return nil
}

// apply configures the node. The default stays silent — the
// summary reports bans when any actually happen — while a
// non-default choice is named up front so the run says which
// policy it is enforcing.
func (f *banFlag) apply(out io.Writer, node *swarm.Node) {
	node.ConfigurePeerBans(*f.duration)
	switch {
	case *f.duration == 0:
		fmt.Fprintln(out, "peer bans: disabled (-ban-corrupt 0); corrupt senders are dropped, not banned")
	case *f.duration != swarm.DefaultBanDuration:
		fmt.Fprintf(out, "peer bans: corrupt senders banned for %s\n", *f.duration)
	}
}

// reportBans prints the ban line shared by the seed and get
// summaries, only when a ban was imposed or enforced — a quiet
// run stays quiet.
func reportBans(out io.Writer, s swarm.Stats) {
	if s.PeersBanned == 0 && s.BannedInbound == 0 && s.BannedOutbound == 0 {
		return
	}
	fmt.Fprintf(out, "peer bans: %d corrupt sender(s) banned, %d inbound and %d outbound connection(s) refused\n",
		s.PeersBanned, s.BannedInbound, s.BannedOutbound)
}
