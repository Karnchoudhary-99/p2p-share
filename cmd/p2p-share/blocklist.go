package main

import (
	"flag"
	"fmt"
	"io"

	"github.com/Karnchoudhary-99/p2p-share/internal/blocklist"
	"github.com/Karnchoudhary-99/p2p-share/internal/swarm"
)

// blocklistFlag carries the -blocklist file shared by seed and get:
// the operator's "never talk to these addresses" list, enforced
// before the handshake in both directions (see docs/blocklist.md).
type blocklistFlag struct {
	path *string
	list *blocklist.List
}

func registerBlocklistFlag(fs *flag.FlagSet) *blocklistFlag {
	return &blocklistFlag{
		path: fs.String("blocklist", "",
			"file of IP addresses/networks/ranges never to connect to or accept from ('!addr' lines are allow exceptions)"),
	}
}

// load reads and parses the file, if one was named. It runs before
// any import, listen or dial: a missing or malformed blocklist
// must fail the run at startup, never leave the operator believing
// addresses are blocked when nothing was loaded.
func (f *blocklistFlag) load() error {
	if *f.path == "" {
		return nil
	}
	list, err := blocklist.LoadFile(*f.path)
	if err != nil {
		return err
	}
	f.list = list
	return nil
}

// apply configures the node and names what was loaded, so the run
// says up front which addresses it will refuse.
func (f *blocklistFlag) apply(out io.Writer, node *swarm.Node) {
	if f.list == nil {
		return
	}
	node.ConfigureBlocklist(f.list)
	fmt.Fprintf(out, "blocklist: %d blocked entr%s, %d allow exception(s) from %s\n",
		f.list.Blocks(), pluralY(f.list.Blocks()), f.list.Allows(), *f.path)
}

func pluralY(n int) string {
	if n == 1 {
		return "y"
	}
	return "ies"
}

// reportBlocked prints the refusal line shared by the seed and get
// summaries, only when the list actually turned someone away — a
// quiet run stays quiet.
func reportBlocked(out io.Writer, s swarm.Stats) {
	if s.BlockedInbound > 0 || s.BlockedOutbound > 0 {
		fmt.Fprintf(out, "blocklist refused %d inbound and %d outbound connection(s)\n",
			s.BlockedInbound, s.BlockedOutbound)
	}
}
