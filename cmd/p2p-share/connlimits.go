package main

import (
	"flag"
	"fmt"
	"io"

	"github.com/Karnchoudhary-99/p2p-share/internal/swarm"
)

// connLimitFlags carries the -max-inbound/-max-inbound-per-ip pair
// shared by seed and get. Both default to 0, meaning the node's
// built-in caps (100 total, 20 per IP); a positive value sets that
// cap, and -1 disables it for operators who would rather accept
// the connection-flood risk than refuse a peer.
type connLimitFlags struct {
	maxInbound      *int
	maxInboundPerIP *int
}

func registerConnLimitFlags(fs *flag.FlagSet) *connLimitFlags {
	return &connLimitFlags{
		maxInbound: fs.Int("max-inbound", 0,
			"cap on simultaneous inbound peer connections (default 100, -1 = unlimited)"),
		maxInboundPerIP: fs.Int("max-inbound-per-ip", 0,
			"cap on simultaneous inbound connections from one IP (default 20, -1 = unlimited)"),
	}
}

// check rejects values below -1 before any file or network work:
// a typo'd cap must fail fast, never quietly become some other
// limit than the operator typed.
func (f *connLimitFlags) check() error {
	if *f.maxInbound < -1 {
		return fmt.Errorf("-max-inbound %d is invalid (0 = default, -1 = unlimited, or a positive cap)", *f.maxInbound)
	}
	if *f.maxInboundPerIP < -1 {
		return fmt.Errorf("-max-inbound-per-ip %d is invalid (0 = default, -1 = unlimited, or a positive cap)", *f.maxInboundPerIP)
	}
	return nil
}

// apply configures the node and, when the operator set either
// flag, reports the effective caps so a capped (or uncapped) run
// says so up front instead of surprising them at refusal time.
func (f *connLimitFlags) apply(out io.Writer, node *swarm.Node) {
	node.ConfigureConnectionLimits(swarm.ConnectionLimits{
		MaxInbound:      *f.maxInbound,
		MaxInboundPerIP: *f.maxInboundPerIP,
	})
	if *f.maxInbound != 0 || *f.maxInboundPerIP != 0 {
		s := node.Stats()
		fmt.Fprintf(out, "inbound connection limits: %s total, %s per IP\n",
			capText(s.MaxInbound), capText(s.MaxInboundPerIP))
	}
}

// capText renders an effective cap for the terminal: 0 is the
// node's spelling of "no cap".
func capText(cap int) string {
	if cap <= 0 {
		return "unlimited"
	}
	return fmt.Sprintf("%d", cap)
}

// reportInboundRefused prints the refusal line shared by the seed
// and get summaries, only when the caps actually turned someone
// away — a quiet run stays quiet.
func reportInboundRefused(out io.Writer, s swarm.Stats) {
	if s.InboundRefused > 0 {
		fmt.Fprintf(out, "inbound limits refused %d connection(s) (caps: %s total, %s per IP)\n",
			s.InboundRefused, capText(s.MaxInbound), capText(s.MaxInboundPerIP))
	}
}
