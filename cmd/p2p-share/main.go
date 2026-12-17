// Command p2p-share shares files peer-to-peer, BitTorrent-style.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Karnchoudhary-99/p2p-share/internal/blocklist"
	"github.com/Karnchoudhary-99/p2p-share/internal/dht"
	"github.com/Karnchoudhary-99/p2p-share/internal/magnet"
	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
	"github.com/Karnchoudhary-99/p2p-share/internal/store"
	"github.com/Karnchoudhary-99/p2p-share/internal/swarm"
	"github.com/Karnchoudhary-99/p2p-share/internal/tracker"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: p2p-share <manifest|show|verify|check|seed|get|tracker|magnet|dht|keygen|sign|version> ...")
	}
	switch args[0] {
	case "manifest":
		return cmdManifest(args[1:], out)
	case "show":
		return cmdShow(args[1:], out)
	case "verify":
		return cmdVerify(args[1:], out)
	case "check":
		return cmdCheck(args[1:], out)
	case "seed":
		return cmdSeed(args[1:], out)
	case "get":
		return cmdGet(args[1:], out)
	case "tracker":
		return cmdTracker(args[1:], out)
	case "magnet":
		return cmdMagnet(args[1:], out)
	case "dht":
		return cmdDHT(args[1:], out)
	case "keygen":
		return cmdKeygen(args[1:], out)
	case "sign":
		return cmdSign(args[1:], out)
	case "version", "-version", "--version":
		return cmdVersion(args[1:], out)
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

// manifest <file|dir> [-piece-size N] [-o out.json] writes a piece
// manifest; a directory becomes a multi-file manifest for the tree.
func cmdManifest(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("manifest", flag.ContinueOnError)
	pieceSize := fs.Int64("piece-size", manifest.DefaultPieceSize, "piece size in bytes")
	output := fs.String("o", "", "output manifest path (default <file>.manifest.json)")
	signKey := fs.String("sign-key", "", "publisher private key file: sign the manifest at creation")
	asJSON := fs.Bool("json", false, "print the created manifest summary as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: p2p-share manifest [-piece-size N] [-o out] [-sign-key keyfile] [-json] <file|dir>")
	}
	m, err := manifest.BuildPath(fs.Arg(0), *pieceSize)
	if err != nil {
		return err
	}
	if *signKey != "" {
		if err := signWithKeyFile(m, *signKey); err != nil {
			return err
		}
	}
	dest := *output
	if dest == "" {
		dest = fs.Arg(0) + ".manifest.json"
	}
	if err := m.Save(dest); err != nil {
		return err
	}
	if *asJSON {
		sum := summarizeManifest(m)
		sum.ManifestPath = dest
		return writeJSON(out, sum)
	}
	if m.IsMultiFile() {
		fmt.Fprintf(out, "%s: %d files, %d bytes, %d pieces of %d, root %s\nmanifest written to %s\n",
			m.Name, len(m.Files), m.Size, len(m.Pieces), m.PieceSize, m.RootHash, dest)
	} else {
		fmt.Fprintf(out, "%s: %d bytes, %d pieces of %d, root %s\nmanifest written to %s\n",
			m.Name, m.Size, len(m.Pieces), m.PieceSize, m.RootHash, dest)
	}
	if m.IsSigned() {
		fmt.Fprintf(out, "signer: %s\nfingerprint: %s\n", m.SignerPublicKey(), m.SignerFingerprint())
	}
	if link, err := magnet.FromManifest(m, nil, nil); err == nil {
		fmt.Fprintf(out, "magnet: %s\n", link)
	}
	return nil
}

// magnet [-tracker url ...] [-peer host:port ...] <manifest.json>
// prints the shareable magnet link for a manifest. Tracker and peer
// hints ride along in the link so whoever receives it can find the
// swarm — and fetch the manifest itself from a peer — with nothing
// else out of band.
func cmdMagnet(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("magnet", flag.ContinueOnError)
	var trackers, peers, webSeeds repeatFlag
	fs.Var(&trackers, "tracker", "tracker base URL to embed as a hint (repeatable)")
	fs.Var(&peers, "peer", "peer address host:port to embed as a hint (repeatable)")
	fs.Var(&webSeeds, "webseed", "http(s) URL hosting the file/stream to embed as a hint (repeatable)")
	asJSON := fs.Bool("json", false, "print the link and its embedded hints as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: p2p-share magnet [-tracker url ...] [-peer host:port ...] [-webseed url ...] [-json] <manifest.json>")
	}
	m, err := manifest.Load(fs.Arg(0))
	if err != nil {
		return err
	}
	link, err := magnet.FromManifestWithHints(m, trackers, peers, webSeeds)
	if err != nil {
		return err
	}
	if *asJSON {
		// Report the hints as embedded, not as typed: parse the
		// built link back and re-render it, so the reported link
		// is the canonical deduped one the hint lists describe.
		parsed, err := magnet.Parse(link.String())
		if err != nil {
			return err
		}
		return writeJSON(out, magnetResult{
			Magnet: parsed.String(), RootHash: parsed.RootHash, Name: parsed.Name,
			Trackers: orEmpty(parsed.Trackers), Peers: orEmpty(parsed.Peers),
			WebSeeds: orEmpty(parsed.WebSeeds), TrustedKey: parsed.TrustedKey,
		})
	}
	fmt.Fprintln(out, link)
	return nil
}

// show [-json] <manifest.json> prints a manifest summary.
func cmdShow(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("show", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print the summary as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: p2p-share show [-json] <manifest.json>")
	}
	m, err := manifest.Load(fs.Arg(0))
	if err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(out, summarizeManifest(m))
	}
	fmt.Fprintf(out, "name: %s\nsize: %d\npiece_size: %d\npieces: %d\nroot_hash: %s\n",
		m.Name, m.Size, m.PieceSize, len(m.Pieces), m.RootHash)
	if m.IsSigned() {
		fmt.Fprintf(out, "signature: ed25519, verified\nsigner: %s\nfingerprint: %s\n",
			m.SignerPublicKey(), m.SignerFingerprint())
	} else {
		fmt.Fprintf(out, "signature: none (unsigned)\n")
	}
	if link, err := magnet.FromManifest(m, nil, nil); err == nil {
		fmt.Fprintf(out, "magnet: %s\n", link)
	}
	if m.IsMultiFile() {
		fmt.Fprintf(out, "files: %d\n", len(m.Files))
		for _, f := range m.Files {
			// Piece ranges are what a selective `get -only` would
			// fetch for this file, boundary pieces included.
			switch first, last, ok := m.PieceRange(f); {
			case !ok:
				fmt.Fprintf(out, "  %s (%d bytes, no pieces)\n", f.Path, f.Size)
			case first == last:
				fmt.Fprintf(out, "  %s (%d bytes, piece %d)\n", f.Path, f.Size, first)
			default:
				fmt.Fprintf(out, "  %s (%d bytes, pieces %d-%d)\n", f.Path, f.Size, first, last)
			}
		}
	}
	return nil
}

// verify [-json] <manifest.json> <file|dir> checks every piece in
// place.
func cmdVerify(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "print the result as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return fmt.Errorf("usage: p2p-share verify [-json] <manifest.json> <file|dir>")
	}
	m, err := manifest.Load(fs.Arg(0))
	if err != nil {
		return err
	}
	res := verifyResult{Name: m.Name, Path: fs.Arg(1), Pieces: len(m.Pieces), RootHash: m.RootHash}
	if err := m.VerifyPath(fs.Arg(1)); err != nil {
		if *asJSON {
			res.Error = err.Error()
			if jerr := writeJSON(out, res); jerr != nil {
				return jerr
			}
		}
		return err
	}
	res.OK = true
	if *asJSON {
		return writeJSON(out, res)
	}
	fmt.Fprintf(out, "ok: %d pieces verified, root %s\n", len(m.Pieces), m.RootHash)
	return nil
}

// defaultStoreDir keeps pieces under .p2p-share/<root-prefix>/ so
// re-running get resumes and seed reuses what is already verified.
func defaultStoreDir(m *manifest.Manifest) string {
	return filepath.Join(".p2p-share", m.RootHash[:12])
}

func openNode(manifestPath, dir string) (*swarm.Node, error) {
	m, err := manifest.Load(manifestPath)
	if err != nil {
		return nil, err
	}
	return openNodeManifest(m, dir)
}

func openNodeManifest(m *manifest.Manifest, dir string) (*swarm.Node, error) {
	if dir == "" {
		dir = defaultStoreDir(m)
	}
	st, err := store.Open(dir, m)
	if err != nil {
		return nil, err
	}
	return swarm.New(m, st)
}

// seed [-addr host:port] [-dir pieces] <manifest.json> <file|dir>
// imports the file or tree into the piece store (verifying every
// piece against the manifest) and serves it until interrupted.
func cmdSeed(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("seed", flag.ContinueOnError)
	addr := fs.String("addr", ":6881", "listen address")
	dir := fs.String("dir", "", "piece store directory (default .p2p-share/<root>)")
	var trackerURLs repeatFlag
	fs.Var(&trackerURLs, "tracker", "tracker base URL to announce to, e.g. http://127.0.0.1:6969 (repeatable; announces to all)")
	announce := fs.String("announce", "", "host:port peers should dial (default: listen address, loopback if wildcard)")
	var dhtBoot repeatFlag
	fs.Var(&dhtBoot, "dht", "DHT bootstrap node host:port to announce through (repeatable)")
	dhtAddr := fs.String("dht-addr", ":0", "UDP address for this seeder's DHT node")
	dhtKnown := fs.String("dht-known", "", "known-nodes file: rejoin the DHT through nodes saved by an earlier run, and save this run's nodes back")
	maxUp := fs.String("max-upload", "", "upload cap, e.g. 500KB or 2MiB (default unlimited)")
	maxDown := fs.String("max-download", "", "download cap for pieces received while seeding (default unlimited)")
	var seedPeers repeatFlag
	fs.Var(&seedPeers, "peer", "existing swarm peer host:port to connect to outbound (repeatable); peer exchange then introduces both sides to the rest of the swarm")
	noPEX := fs.Bool("no-pex", false, "disable peer exchange: do not gossip or learn peer addresses")
	var trustedKeys repeatFlag
	fs.Var(&trustedKeys, "trusted-key", "publisher public key (hex) the manifest must be signed by (repeatable)")
	goalFlags := registerSeedGoalFlags(fs)
	connLimits := registerConnLimitFlags(fs)
	blocked := registerBlocklistFlag(fs)
	bans := registerBanFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return fmt.Errorf("usage: p2p-share seed [-addr host:port] [-peer host:port ...] [-tracker url ...] [-dht host:port ...] [-dht-known file] [-announce host:port] [-no-pex] [-trusted-key hex ...] [-until-ratio n] [-seed-time d] [-max-inbound n] [-max-inbound-per-ip n] [-blocklist file] [-ban-corrupt d] [-dir pieces] <manifest.json> <file|dir>")
	}
	if err := goalFlags.check(); err != nil {
		return err
	}
	if err := connLimits.check(); err != nil {
		return err
	}
	if err := bans.check(); err != nil {
		return err
	}
	// A typo'd tracker fails before the import and listen, not
	// after seeding has started announcing nowhere.
	trackers, err := normalizeTrackers(trackerURLs)
	if err != nil {
		return err
	}
	if err := blocked.load(); err != nil {
		return err
	}
	node, err := openNode(fs.Arg(0), *dir)
	if err != nil {
		return err
	}
	if err := enforceTrusted(out, node.Manifest(), trustedKeys); err != nil {
		return err
	}
	if err := applyBandwidth(out, node, *maxUp, *maxDown); err != nil {
		return err
	}
	connLimits.apply(out, node)
	blocked.apply(out, node)
	bans.apply(out, node)
	if err := node.Store().ImportPath(fs.Arg(1)); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	m := node.Manifest()
	goal := goalFlags.goal(m.Size)
	fmt.Fprintf(out, "seeding %s (%d pieces, root %s) on %s — %s\n",
		m.Name, len(m.Pieces), m.RootHash, ln.Addr(), describeSeedGoal(goal))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	// A seed goal ends serving exactly as Ctrl-C does — tracker
	// stopped event, DHT save, final totals — only the reason
	// printed at the end differs.
	ctx, goalReason, cancelGoal := startSeedGoal(ctx, node, goal)
	defer cancelGoal()
	// Peer exchange gossips the address peers should dial, so it
	// needs the announce address even without a tracker or DHT.
	announceAddr, err := resolveAnnounceAddr(ln.Addr(), *announce)
	if err != nil {
		return err
	}
	node.ConfigurePeerExchange(!*noPEX)
	if err := node.ConfigureAdvertiseAddr(announceAddr); err != nil {
		return err
	}
	// Join an existing swarm outbound if asked. A peer being down
	// never stops seeding: the connection retries in the
	// background, and inbound peers are served regardless.
	serveCtx, cancelServe := context.WithCancel(context.Background())
	defer cancelServe()
	for _, peerAddr := range seedPeers {
		go connectSeedPeer(ctx, serveCtx, out, node, peerAddr)
	}
	finishAnnounce := func() {}
	if len(trackers) > 0 || len(dhtBoot) > 0 || *dhtKnown != "" {
		if len(trackers) > 0 {
			finishAnnounce = startAnnouncingAll(ctx, out, trackers, m.RootHash, announceAddr)
		}
		if len(dhtBoot) > 0 || *dhtKnown != "" {
			_, portStr, err := net.SplitHostPort(announceAddr)
			if err != nil {
				return err
			}
			tcpPort, err := strconv.Atoi(portStr)
			if err != nil {
				return err
			}
			finishDHT := startDHTAnnouncing(ctx, out, *dhtAddr, dhtBoot, *dhtKnown, m.RootHash, tcpPort)
			prev := finishAnnounce
			finishAnnounce = func() { finishDHT(); prev() }
		}
	}
	// A quiet seeder looks identical to a stuck one; report peers
	// and transfer totals periodically while serving.
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s := node.Stats()
				fmt.Fprintf(out, "peers %d, uploaded %s%s, downloaded %s\n",
					len(s.Peers), humanBytes(s.Uploaded), ratioSuffix(goal, s.Uploaded), humanBytes(s.Downloaded))
			}
		}
	}()
	serveErr := make(chan error, 1)
	go func() { serveErr <- node.Serve(serveCtx, ln) }()
	var reason swarm.SeedGoalReason
	goalMet := false
	select {
	case err := <-serveErr:
		if err != nil && !errors.Is(err, context.Canceled) {
			finishAnnounce()
			return err
		}
	case <-ctx.Done():
		// Ctrl-C or seed goal. Only a goal drains: an interrupt
		// means stop now. On a goal the listener closes and
		// announces withdraw first, then interested peers are
		// let finish before connections are cut.
		reason, goalMet = seedGoalStopped(goalReason)
		if goalMet {
			ln.Close()
			finishAnnounce()
			drainInterestedPeers(out, node, seedDrainTimeout)
		} else {
			finishAnnounce()
		}
		cancelServe()
		<-serveErr
	}
	s := node.Stats()
	if goalMet {
		fmt.Fprintf(out, "seed goal reached (%s): uploaded %s%s, downloaded %s\n",
			reason, humanBytes(s.Uploaded), ratioSuffix(goal, s.Uploaded), humanBytes(s.Downloaded))
	} else {
		fmt.Fprintf(out, "stopped: uploaded %s%s, downloaded %s\n",
			humanBytes(s.Uploaded), ratioSuffix(goal, s.Uploaded), humanBytes(s.Downloaded))
	}
	if s.PeerExchangeLearned > 0 || s.KnownPeers > 0 {
		fmt.Fprintf(out, "peer exchange: learned %d peer(s), %d known\n",
			s.PeerExchangeLearned, s.KnownPeers)
	}
	reportInboundRefused(out, s)
	reportBlocked(out, s)
	reportBans(out, s)
	return nil
}

// connectSeedPeer keeps an outbound connection from a seeder to an
// existing swarm peer, reconnecting after drops. It exists for
// peer exchange: each side gossips its advertised address and
// known peers, so two seeders that connect once can introduce
// every future leecher to both. Failures are reported, never
// fatal — seeding inbound peers continues either way.
// retryCtx bounds reconnecting (it ends at Ctrl-C or when a seed
// goal fires); connCtx bounds each connection itself and outlives
// retryCtx by the seed-goal drain, so an interested peer on an
// outbound connection is let finish like an inbound one.
func connectSeedPeer(retryCtx, connCtx context.Context, out io.Writer, node *swarm.Node, addr string) {
	for {
		err := node.Connect(connCtx, addr)
		if errors.Is(err, swarm.ErrPeerBlocked) {
			// Retrying cannot help: the operator's own list
			// refuses this peer. Say so once and stop.
			fmt.Fprintf(out, "peer %s is blocklisted; not connecting\n", addr)
			return
		}
		if errors.Is(err, swarm.ErrPeerBanned) || node.IsBanned(addr) {
			// The peer was caught sending corrupt data (possibly
			// on the connection that just ended) and is banned:
			// retrying would only be refused, and spam the log
			// every 5s until the ban expires. Say so once and
			// stop; a restart, or the ban expiring and a fresh
			// seed run, is the way back.
			fmt.Fprintf(out, "peer %s is banned for sending corrupt data; not connecting\n", addr)
			return
		}
		if retryCtx.Err() != nil {
			return
		}
		fmt.Fprintf(out, "peer %s connection ended: %v (retrying in 5s)\n", addr, err)
		select {
		case <-retryCtx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

// dht [-addr host:port] [-bootstrap host:port ...] [-known file]
// [-refresh 15m] runs a standalone DHT node until interrupted: a
// bootstrap point other nodes join through and a holder of peer
// announces. It serves no pieces itself; seeders and leechers run
// their own short-lived DHT nodes and meet here. With -bootstrap
// it also joins an existing DHT, with -known it rejoins through
// nodes saved by an earlier run and saves its table back (on
// refresh and on shutdown), and every -refresh it pings stale
// contacts and explores stale buckets so the table it hands to
// joiners stays alive. -refresh 0 disables periodic refresh.
func cmdDHT(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("dht", flag.ContinueOnError)
	addr := fs.String("addr", ":6882", "UDP listen address")
	var bootstraps repeatFlag
	fs.Var(&bootstraps, "bootstrap", "existing DHT node host:port to join through (repeatable)")
	known := fs.String("known", "", "known-nodes file to rejoin through and save back to")
	refresh := fs.Duration("refresh", dht.DefaultRefreshAge, "routing-table refresh interval (0 disables)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: p2p-share dht [-addr host:port] [-bootstrap host:port ...] [-known file] [-refresh 15m]")
	}
	if *refresh < 0 {
		return fmt.Errorf("-refresh must not be negative")
	}
	node, err := dht.Listen(*addr)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "dht node %s listening on %s (udp) — Ctrl-C to stop\n", node.ID(), node.Addr())
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	knownAddrs := loadKnownNodes(out, node, *known)
	if join := mergePeers(bootstraps, knownAddrs); len(join) > 0 {
		joinCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		if err := node.Bootstrap(joinCtx, join); err != nil {
			// Still a useful bootstrap point for others even if
			// the nodes it tried to join through are gone.
			fmt.Fprintf(out, "dht bootstrap failed (serving anyway): %v\n", err)
		} else {
			fmt.Fprintf(out, "joined DHT through %d node(s), %d known\n", len(join), node.Routing().Len())
		}
		cancel()
	}
	if len(knownAddrs) > 0 {
		// Verify saved contacts now rather than at the first
		// refresh tick: dead ones should not be handed to the
		// first joiners.
		refreshDHTNode(ctx, out, node)
	}
	saveKnownNodes(out, node, *known)
	if *refresh > 0 {
		go func() {
			ticker := time.NewTicker(*refresh)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					refreshDHTNode(ctx, out, node)
					saveKnownNodes(out, node, *known)
				}
			}
		}()
	}
	_ = node.Serve(ctx)
	saveKnownNodes(out, node, *known)
	if err := node.Close(); err != nil {
		return err
	}
	fmt.Fprintf(out, "dht stopped: %d known node(s), %d swarm(s) with announced peers\n",
		node.Routing().Len(), node.Peers().Roots())
	return nil
}

// loadKnownNodes folds a known-nodes file into node's routing
// table and returns the saved addresses to bootstrap through. A
// missing file is a first run, not an error; a broken one is
// reported and ignored — discovery must not die over a cache.
func loadKnownNodes(out io.Writer, node *dht.Node, path string) []string {
	if path == "" {
		return nil
	}
	added, err := node.LoadKnownNodes(path)
	if errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(out, "dht known-nodes file %s not found yet (will save on exit)\n", path)
		return nil
	}
	if err != nil {
		fmt.Fprintf(out, "dht known-nodes file ignored: %v\n", err)
		return nil
	}
	fmt.Fprintf(out, "loaded %d known DHT node(s) from %s\n", added, path)
	addrs := make([]string, 0, added)
	for _, c := range node.Routing().Contacts() {
		addrs = append(addrs, c.Addr)
	}
	return addrs
}

// saveKnownNodes persists node's routing table, reporting (never
// failing on) errors: the table is a cache for next time.
func saveKnownNodes(out io.Writer, node *dht.Node, path string) {
	if path == "" {
		return
	}
	if err := node.SaveKnownNodes(path); err != nil {
		fmt.Fprintf(out, "dht known-nodes save failed: %v\n", err)
	}
}

// refreshDHTNode runs one routing-table refresh and reports it.
func refreshDHTNode(ctx context.Context, out io.Writer, node *dht.Node) {
	refreshCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	stats, err := node.Refresh(refreshCtx, dht.DefaultRefreshAge)
	if err != nil {
		fmt.Fprintf(out, "dht refresh stopped: %v\n", err)
		return
	}
	fmt.Fprintf(out, "dht refresh: %d checked, %d alive, %d removed, %d replaced, %d bucket(s) explored, %d known\n",
		stats.Checked, stats.Alive, stats.Removed, stats.Replaced, stats.Buckets, node.Routing().Len())
}

// dhtReannounceInterval refreshes a seeder's DHT announce well
// inside the peer-store TTL (15 minutes), so one lost round of
// datagrams never drops a live seeder from discovery.
const dhtReannounceInterval = 5 * time.Minute

// startDHTAnnouncing joins the DHT through the bootstrap nodes
// and announces tcpPort for rootHash, refreshing until ctx ends.
// Like the tracker path, a DHT outage never stops seeding:
// failures are reported and retried on the next tick, since
// direct -peer connections keep working without discovery. The
// first attempt runs synchronously so a seeder that prints
// "announced to DHT" is actually discoverable. The returned
// function closes the DHT node.
func startDHTAnnouncing(ctx context.Context, out io.Writer, listenAddr string, bootstraps []string, knownPath, rootHash string, tcpPort int) func() {
	root, err := dht.ParseID(rootHash)
	if err != nil {
		fmt.Fprintf(out, "dht announce skipped: %v\n", err)
		return func() {}
	}
	node, err := dht.Listen(listenAddr)
	if err != nil {
		fmt.Fprintf(out, "dht announce failed (seeding continues): %v\n", err)
		return func() {}
	}
	knownAddrs := loadKnownNodes(out, node, knownPath)
	join := mergePeers(bootstraps, knownAddrs)
	if len(join) == 0 {
		// -dht-known with no saved nodes yet and no -dht: there
		// is nobody to announce to. Say so once, clearly, instead
		// of a bootstrap error on every tick; seeding continues.
		fmt.Fprintf(out, "dht announce skipped: no bootstrap nodes and no known nodes saved yet (pass -dht once to populate %s)\n", knownPath)
	}
	announceOnce := func() {
		if len(join) == 0 {
			return
		}
		attemptCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if err := node.Bootstrap(attemptCtx, join); err != nil {
			fmt.Fprintf(out, "dht bootstrap failed (seeding continues, will retry): %v\n", err)
			return
		}
		accepted, err := node.Announce(attemptCtx, root, tcpPort)
		if err != nil {
			fmt.Fprintf(out, "dht announce failed (seeding continues, will retry): %v\n", err)
			return
		}
		fmt.Fprintf(out, "announced to DHT as port %d (%d node(s) accepted, %d known)\n",
			tcpPort, accepted, node.Routing().Len())
		// Keep the table honest between announces and the saved
		// file current: refresh pings only stale contacts, so
		// this is cheap on the 5-minute tick.
		if _, err := node.Refresh(attemptCtx, dht.DefaultRefreshAge); err == nil {
			saveKnownNodes(out, node, knownPath)
		}
	}
	announceOnce()
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(dhtReannounceInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				announceOnce()
			}
		}
	}()
	return func() {
		node.Close()
		saveKnownNodes(out, node, knownPath)
		select {
		case <-done:
		case <-time.After(6 * time.Second):
		}
	}
}

// humanBytes renders a byte count for terminal output: exact below
// 1 KiB, one decimal above.
func humanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

// parseBandwidth parses a rate limit into bytes per second. Plain
// numbers are bytes/sec; suffixes KB/MB/GB are decimal (1000-based,
// as ISPs quote them) and KiB/MiB/GiB binary (1024-based). A
// trailing /s is accepted and ignored, fractions are allowed
// ("1.5MiB"), and "0" means unlimited. Anything else — negatives,
// unknown units, overflow — is an error rather than a silent guess,
// because a mistyped cap that quietly becomes unlimited is exactly
// the failure the flag exists to prevent.
func parseBandwidth(v string) (int64, error) {
	v = strings.TrimSpace(strings.ToLower(v))
	v = strings.TrimSuffix(v, "/s")
	if v == "" {
		return 0, fmt.Errorf("empty bandwidth value")
	}
	units := []struct {
		suffix string
		mult   float64
	}{
		{"kib", 1 << 10}, {"mib", 1 << 20}, {"gib", 1 << 30},
		{"kb", 1e3}, {"mb", 1e6}, {"gb", 1e9},
		{"b", 1},
	}
	mult := float64(1)
	num := v
	for _, u := range units {
		if strings.HasSuffix(v, u.suffix) {
			mult = u.mult
			num = strings.TrimSpace(strings.TrimSuffix(v, u.suffix))
			break
		}
	}
	f, err := strconv.ParseFloat(num, 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("invalid bandwidth %q (want e.g. 500KB, 2MiB, 1048576)", v)
	}
	if f < 0 {
		return 0, fmt.Errorf("bandwidth %q is negative", v)
	}
	bytesPerSec := f * mult
	if bytesPerSec > 1<<62 {
		return 0, fmt.Errorf("bandwidth %q is implausibly large", v)
	}
	return int64(bytesPerSec), nil
}

// applyBandwidth parses the -max-upload/-max-download flag values
// and configures the node. Empty means unlimited in that direction.
// It reports the caps it set so a capped run says so up front.
func applyBandwidth(out io.Writer, node *swarm.Node, up, down string) error {
	var upRate, downRate int64
	var err error
	if up != "" {
		if upRate, err = parseBandwidth(up); err != nil {
			return fmt.Errorf("-max-upload: %w", err)
		}
	}
	if down != "" {
		if downRate, err = parseBandwidth(down); err != nil {
			return fmt.Errorf("-max-download: %w", err)
		}
	}
	node.ConfigureBandwidth(upRate, downRate)
	if upRate > 0 || downRate > 0 {
		fmt.Fprintf(out, "bandwidth caps: upload %s/s, download %s/s (0 = unlimited)\n",
			humanBytes(upRate), humanBytes(downRate))
	}
	return nil
}

// repeatFlag collects a repeated string flag (-peer, -only).
type repeatFlag []string

func (p *repeatFlag) String() string { return fmt.Sprint([]string(*p)) }
func (p *repeatFlag) Set(v string) error {
	*p = append(*p, v)
	return nil
}

// parseBlockSize parses the -block-size flag: empty means the
// default, otherwise a byte size in the same notation as the
// bandwidth flags (16KiB, 32768). Out-of-range values are an error
// rather than a silent clamp, so a typo cannot quietly change the
// request pattern.
func parseBlockSize(v string) (int, error) {
	if v == "" {
		return 0, nil
	}
	n, err := parseBandwidth(v)
	if err != nil {
		return 0, fmt.Errorf("-block-size: %w", err)
	}
	if n < 1024 || n > 128*1024 {
		return 0, fmt.Errorf("-block-size %s is outside 1KiB-128KiB", v)
	}
	return int(n), nil
}

// get -peer host:port [-peer ...] [-only path ...] [-o out]
// [-dir pieces] <manifest.json> downloads every missing piece
// rarest-first from the given peers and assembles the file (or, for
// a multi-file manifest, the directory tree under -o). With -only,
// just the named files/directories of a multi-file manifest are
// fetched and assembled; pieces no selected file needs are never
// requested. Pieces already in the store are kept, so an interrupted
// get resumes where it left off.
func cmdGet(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("get", flag.ContinueOnError)
	var peers, only repeatFlag
	fs.Var(&peers, "peer", "peer address host:port (repeatable)")
	fs.Var(&only, "only", "file or directory to download from a multi-file manifest (repeatable; default: everything)")
	output := fs.String("o", "", "output path (default the manifest's file name)")
	dir := fs.String("dir", "", "piece store directory (default .p2p-share/<root>)")
	var trackerURLs repeatFlag
	fs.Var(&trackerURLs, "tracker", "tracker base URL to discover peers from, e.g. http://127.0.0.1:6969 (repeatable; all are asked and peers merged)")
	var dhtBoot repeatFlag
	fs.Var(&dhtBoot, "dht", "DHT bootstrap node host:port to discover peers through (repeatable)")
	dhtKnown := fs.String("dht-known", "", "known-nodes file: discover through nodes saved by an earlier run, and save this run's nodes back")
	var webSeeds repeatFlag
	fs.Var(&webSeeds, "webseed", "http(s) URL hosting the file/stream; pieces are range-fetched and hash-verified (repeatable)")
	requestTimeout := fs.Duration("request-timeout", 30*time.Second, "free a piece for another peer after this long unanswered")
	noEndgame := fs.Bool("no-endgame", false, "do not duplicate-request the last pieces (saves duplicate traffic)")
	sequential := fs.Bool("sequential", false, "fetch pieces in order, lowest first, so the start of the file lands first (default: rarest-first, better for the swarm)")
	maxUp := fs.String("max-upload", "", "upload cap while serving pieces during the download, e.g. 500KB (default unlimited)")
	maxDown := fs.String("max-download", "", "download cap, e.g. 2MiB (default unlimited)")
	listen := fs.String("listen", "", "also listen on host:port while downloading, so other peers can connect and peer exchange can pass our address on")
	announce := fs.String("announce", "", "host:port peers should dial for -listen (default: listen address, loopback if wildcard)")
	noPEX := fs.Bool("no-pex", false, "disable peer exchange: only dial the peers given/discovered, never gossiped ones")
	blockSize := fs.String("block-size", "", "block size for fetching pieces from block-capable peers, e.g. 16KiB (default 16KiB, range 1KiB-128KiB)")
	noBlocks := fs.Bool("no-blocks", false, "fetch whole pieces only, never block requests (cannot fetch pieces over 16 MiB)")
	noPartialResume := fs.Bool("no-partial-resume", false, "do not persist/resume half-fetched pieces; an interrupted get re-fetches their blocks")
	maxPeers := fs.Int("max-peers", 0, "cap on peers dialled in total, including peer-exchange discoveries (default 50)")
	quiet := fs.Bool("quiet", false, "suppress the progress line (for scripts and redirected output); the final summary still prints")
	force := fs.Bool("force", false, "replace the output path even if it already exists with different contents (default: refuse, see docs/safe-output.md)")
	var trustedKeys repeatFlag
	fs.Var(&trustedKeys, "trusted-key", "publisher public key (hex) the manifest must be signed by (repeatable); a magnet link's x.pk pin is always enforced")
	seedAfter := fs.Bool("seed-after", false, "keep seeding after the download completes, until -until-ratio/-seed-time or Ctrl-C (listens on -listen, default :6881)")
	goalFlags := registerSeedGoalFlags(fs)
	connLimits := registerConnLimitFlags(fs)
	blocked := registerBlocklistFlag(fs)
	bans := registerBanFlag(fs)
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: p2p-share get [-peer host:port ...] [-tracker url ...] [-dht host:port ...] [-dht-known file] [-webseed url ...] [-only path ...] [-sequential] [-listen host:port] [-no-pex] [-max-peers n] [-quiet] [-force] [-trusted-key hex ...] [-seed-after [-until-ratio n] [-seed-time d]] [-max-inbound n] [-max-inbound-per-ip n] [-blocklist file] [-ban-corrupt d] [-o out] [-dir pieces] <manifest.json|magnet-link>")
	}
	if *maxPeers < 0 {
		return fmt.Errorf("-max-peers must not be negative")
	}
	if err := goalFlags.check(); err != nil {
		return err
	}
	if err := connLimits.check(); err != nil {
		return err
	}
	if err := bans.check(); err != nil {
		return err
	}
	if goalFlags.set() && !*seedAfter {
		return fmt.Errorf("-until-ratio/-seed-time stop a seeding phase: pass -seed-after to keep seeding after the download")
	}
	blockBytes, err := parseBlockSize(*blockSize)
	if err != nil {
		return err
	}
	// Trackers to try for discovery: the flags first (validated
	// now, so a typo fails before any network work), then any
	// hints embedded in a magnet link. All of them are asked and
	// their peer lists merged; see discoverFromTrackers.
	trackers, err := normalizeTrackers(trackerURLs)
	if err != nil {
		return err
	}
	// Loaded before the magnet bootstrap too: fetching the
	// manifest must honour the list exactly like the download.
	if err := blocked.load(); err != nil {
		return err
	}
	peersDiscovered := false
	var node *swarm.Node
	if magnet.IsMagnet(fs.Arg(0)) {
		link, err := magnet.Parse(fs.Arg(0))
		if err != nil {
			return err
		}
		peers = mergePeers(peers, link.Peers)
		trackers = dedupeTrackers(append(trackers, link.Trackers...))
		webSeeds = mergePeers(webSeeds, link.WebSeeds)
		if link.TrustedKey != "" {
			// The link pins its publisher: enforce it alongside
			// any -trusted-key flags, never instead of them.
			trustedKeys = mergePeers(trustedKeys, []string{link.TrustedKey})
		}
		m, discovered, err := resolveMagnetManifest(out, link, peers, trackers, dhtBoot, *dhtKnown, *dir, trustedKeys, blocked.list)
		if err != nil {
			return err
		}
		peers = mergePeers(peers, discovered)
		peersDiscovered = len(discovered) > 0
		node, err = openNodeManifest(m, *dir)
		if err != nil {
			return err
		}
	} else {
		var err error
		node, err = openNode(fs.Arg(0), *dir)
		if err != nil {
			return err
		}
	}
	if err := applyBandwidth(out, node, *maxUp, *maxDown); err != nil {
		return err
	}
	// The caps guard the -listen socket while downloading and
	// keep guarding it through -seed-after: same node, same caps.
	connLimits.apply(out, node)
	blocked.apply(out, node)
	bans.apply(out, node)
	node.ConfigurePeerExchange(!*noPEX)
	m := node.Manifest()
	if err := enforceTrusted(out, m, trustedKeys); err != nil {
		return err
	}
	// Resolve the selection before touching the network: a typo'd
	// -only must fail fast, not after a download.
	var sel *manifest.Selection
	if len(only) > 0 {
		var err error
		sel, err = m.Select(only)
		if err != nil {
			return err
		}
		fmt.Fprintf(out, "selected %d of %d files (%d bytes, %d of %d pieces)\n",
			len(sel.Files), len(m.Files), sel.Bytes, len(sel.Pieces), len(m.Pieces))
	}
	// wanted is nil for a full download (every piece) and the
	// selection's piece set otherwise — an empty non-nil slice when
	// only empty files were selected, meaning nothing to fetch.
	var wanted []int
	held := node.Store().Complete()
	if sel != nil {
		wanted = append([]int{}, sel.Pieces...)
		held = node.Store().HasAll(sel.Pieces)
	}
	dest := *output
	if dest == "" {
		// The manifest is untrusted input: never let its name walk
		// out of the current directory.
		dest = filepath.Base(m.Name)
		if dest == "." || dest == ".." || dest == string(filepath.Separator) {
			return fmt.Errorf("manifest name %q is not a safe output name; pass -o", m.Name)
		}
	}
	// Safe output (docs/safe-output.md): never silently overwrite
	// an existing path that is not already exactly this content.
	// Checked here, before discovery or any download, so a clash
	// fails fast instead of after the transfer. Assembly itself
	// is atomic, so even -force preserves the old output when
	// assembly fails.
	if conflict, reason, err := node.Store().OutputConflict(dest, sel); err != nil {
		return err
	} else if conflict != "" {
		if !*force {
			return fmt.Errorf("refusing to overwrite %s: %s; pass -force to replace it or -o for a different output", conflict, reason)
		}
		fmt.Fprintf(out, "-force: replacing %s (%s)\n", conflict, reason)
	}
	if !held && !peersDiscovered && len(trackers) > 0 {
		discovered, err := discoverFromTrackers(out, trackers, m.RootHash)
		if err != nil {
			if len(peers) == 0 && len(webSeeds) == 0 {
				return err
			}
			fmt.Fprintf(out, "tracker discovery failed (using -peer list): %v\n", err)
		} else {
			fmt.Fprintf(out, "tracker returned %d peer(s)\n", len(discovered))
			peers = mergePeers(peers, discovered)
		}
	}
	if !held && !peersDiscovered && (len(dhtBoot) > 0 || *dhtKnown != "") {
		discovered, err := discoverFromDHT(out, dhtBoot, *dhtKnown, m.RootHash)
		if err != nil {
			if len(peers) == 0 && len(webSeeds) == 0 {
				return err
			}
			fmt.Fprintf(out, "dht discovery failed (using -peer list): %v\n", err)
		} else {
			fmt.Fprintf(out, "dht returned %d peer(s)\n", len(discovered))
			peers = mergePeers(peers, discovered)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	// The listener serves both phases: while downloading it makes
	// this leecher a full swarm member others can dial and learn
	// the swarm from; with -seed-after it keeps serving the
	// finished download. -seed-after without -listen uses the
	// seed command's default port.
	listenAddr := *listen
	if *seedAfter && listenAddr == "" {
		listenAddr = ":6881"
	}
	var ln net.Listener
	var announceAddr string
	var serveCtx context.Context
	if listenAddr != "" && (!held || *seedAfter) {
		var err error
		ln, err = net.Listen("tcp", listenAddr)
		if err != nil {
			return err
		}
		announceAddr, err = resolveAnnounceAddr(ln.Addr(), *announce)
		if err != nil {
			ln.Close()
			return err
		}
		if err := node.ConfigureAdvertiseAddr(announceAddr); err != nil {
			ln.Close()
			return err
		}
		var cancelServe context.CancelFunc
		serveCtx, cancelServe = context.WithCancel(ctx)
		defer cancelServe()
		go func() { _ = node.Serve(serveCtx, ln) }()
		if held {
			fmt.Fprintf(out, "listening on %s for seeding\n", ln.Addr())
		} else {
			fmt.Fprintf(out, "listening on %s while downloading\n", ln.Addr())
		}
	}
	if !held {
		if len(peers) == 0 && len(webSeeds) == 0 {
			return fmt.Errorf("no peers or web seeds: pass -peer, -tracker, -dht, -dht-known or -webseed (%d pieces are missing)",
				len(node.Store().MissingPieces(wantedOrAll(wanted, len(m.Pieces)))))
		}
		order := "rarest-first"
		if *sequential {
			order = "sequential"
		}
		fmt.Fprintf(out, "downloading %s: %d pieces missing, %d peer(s), %d web seed(s), %s order\n",
			m.Name, len(node.Store().MissingPieces(wantedOrAll(wanted, len(m.Pieces)))), len(peers), len(webSeeds), order)
		start := time.Now()
		// Progress: pieces, percent, bytes, smoothed speed and
		// ETA on one throttled line (see progress.go).
		reporter := newProgressReporter(out, *quiet)
		err := node.Download(ctx, peers, swarm.DownloadOptions{
			RequestTimeout:  *requestTimeout,
			NoEndgame:       *noEndgame,
			Sequential:      *sequential,
			BlockSize:       blockBytes,
			NoBlocks:        *noBlocks,
			NoPartialResume: *noPartialResume,
			Wanted:          wanted,
			WebSeeds:        webSeeds,
			MaxPeers:        *maxPeers,
			OnProgress:      reporter.report,
		})
		reporter.finish()
		if err != nil {
			// A download that failed because every peer was
			// blocklisted should say so, not just fail.
			reportBlocked(out, node.Stats())
			reportBans(out, node.Stats())
			return err
		}
		s := node.Stats()
		elapsed := time.Since(start)
		rate := float64(0)
		if elapsed > 0 {
			rate = float64(s.Downloaded) / elapsed.Seconds()
		}
		fmt.Fprintf(out, "transferred: downloaded %s, uploaded %s in %s (avg %s/s down)\n",
			humanBytes(s.Downloaded), humanBytes(s.Uploaded),
			elapsed.Round(time.Millisecond), humanBytes(int64(rate)))
		if s.WebSeedPieces > 0 || s.WebSeedFailures > 0 {
			fmt.Fprintf(out, "web seeds: %d piece(s), %s, %d failed fetch(es)\n",
				s.WebSeedPieces, humanBytes(s.WebSeedBytes), s.WebSeedFailures)
		}
		if s.ThrottleWaits > 0 {
			fmt.Fprintf(out, "bandwidth caps paced %d transfer(s), %s of waiting\n",
				s.ThrottleWaits, s.ThrottleWait.Round(time.Millisecond))
		}
		if s.PeerExchangeLearned > 0 || s.PeerExchangeDialed > 0 {
			fmt.Fprintf(out, "peer exchange: learned %d peer(s), dialed %d, %d known\n",
				s.PeerExchangeLearned, s.PeerExchangeDialed, s.KnownPeers)
		}
		if s.RequestsTimedOut > 0 || s.EndgameDuplicates > 0 {
			fmt.Fprintf(out, "scheduling: %d request(s) timed out, %d endgame duplicate(s), %d cancel(s) sent\n",
				s.RequestsTimedOut, s.EndgameDuplicates, s.CancelsSent)
		}
		if s.BlocksReceived > 0 || s.BlocksServed > 0 {
			fmt.Fprintf(out, "blocks: %d received, %d served\n",
				s.BlocksReceived, s.BlocksServed)
		}
		if s.BlocksResumed > 0 {
			fmt.Fprintf(out, "partial resume: %d block(s) reused from an earlier run\n",
				s.BlocksResumed)
		}
		if s.PartialSaveFailures > 0 {
			fmt.Fprintf(out, "partial resume: %d block(s) could not be saved for resume\n",
				s.PartialSaveFailures)
		}
		reportInboundRefused(out, s)
		reportBlocked(out, s)
		reportBans(out, s)
	}
	contentBytes := m.Size
	if sel != nil {
		if err := node.Store().AssembleSelection(dest, sel); err != nil {
			return assembleHint(err)
		}
		fmt.Fprintf(out, "done: %s (%d of %d files, %d bytes, root %s)\n",
			dest, len(sel.Files), len(m.Files), sel.Bytes, m.RootHash)
		contentBytes = sel.Bytes
	} else {
		if err := node.Store().Assemble(dest); err != nil {
			return assembleHint(err)
		}
		if m.IsMultiFile() {
			fmt.Fprintf(out, "done: %s (%d files, %d bytes, root %s)\n", dest, len(m.Files), m.Size, m.RootHash)
		} else {
			fmt.Fprintf(out, "done: %s (%d bytes, root %s)\n", dest, m.Size, m.RootHash)
		}
	}
	if !*seedAfter {
		return nil
	}
	// Reconnect to everyone this download learned about, not just
	// the peers it started with: peer exchange may have taught it
	// the rest of the swarm, and a seeder that rejoins them can
	// introduce the next leecher to all of it.
	seedPeers := mergePeers(peers, node.KnownPeers())
	return seedAfterDownload(ctx, serveCtx, out, node, ln, announceAddr, seedPeers, trackers, dhtBoot, *dhtKnown, goalFlags.goal(contentBytes))
}

// assembleHint points at the recovery path when assembly fails:
// the usual cause is a piece file that is present (so the download
// believed itself complete) but corrupt on disk, which only the
// deep check can see and repair.
func assembleHint(err error) error {
	return fmt.Errorf("%w (if a held piece is corrupt on disk, run `p2p-share check -repair <manifest.json>` then retry get)", err)
}

// tracker [-addr host:port] runs a peer-discovery tracker until
// interrupted. Seeders announce to it with seed -tracker <url> and
// leechers find them with get -tracker <url>; the tracker itself
// never sees file data.
func cmdTracker(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("tracker", flag.ContinueOnError)
	addr := fs.String("addr", ":6969", "listen address")
	ttl := fs.Duration("ttl", tracker.DefaultTTL, "how long an announce stays valid")
	interval := fs.Duration("interval", tracker.DefaultInterval, "re-announce interval told to peers")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: p2p-share tracker [-addr host:port] [-ttl 90s] [-interval 30s]")
	}
	if *interval >= *ttl {
		return fmt.Errorf("-interval (%s) must be below -ttl (%s) or live peers expire between announces", *interval, *ttl)
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	srv := tracker.Server(ln.Addr().String(), tracker.NewRegistry(*ttl, *interval))
	fmt.Fprintf(out, "tracker listening on http://%s (announce TTL %s, interval %s) — Ctrl-C to stop\n",
		ln.Addr(), *ttl, *interval)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	errCh := make(chan error, 1)
	go func() { errCh <- srv.Serve(ln) }()
	select {
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			return err
		}
		fmt.Fprintln(out, "tracker stopped")
		return nil
	case err := <-errCh:
		return err
	}
}

// resolveAnnounceAddr decides which address a seeder registers with
// the tracker. An explicit -announce wins (NAT, another hostname);
// otherwise the listen address is used, with a wildcard bind mapped
// to loopback so local demos work out of the box.
func resolveAnnounceAddr(listen net.Addr, override string) (string, error) {
	if override != "" {
		if err := tracker.ValidateAddr(override); err != nil {
			return "", fmt.Errorf("-announce: %w", err)
		}
		return override, nil
	}
	tcp, ok := listen.(*net.TCPAddr)
	if !ok {
		return "", fmt.Errorf("cannot announce listen address %s", listen)
	}
	ip := tcp.IP
	if ip == nil || ip.IsUnspecified() {
		ip = net.ParseIP("127.0.0.1")
	}
	return net.JoinHostPort(ip.String(), fmt.Sprint(tcp.Port)), nil
}

// startAnnouncing registers addr with the tracker for rootHash,
// refreshes at the tracker's interval, and sends a stopped event
// when ctx ends. A tracker outage never stops seeding: failures are
// reported and retried on the next tick, since direct -peer
// connections keep working without discovery. The returned function
// waits (briefly) for the stopped event to be sent.
func startAnnouncing(ctx context.Context, out io.Writer, client *tracker.Client, rootHash, addr string) func() {
	done := make(chan struct{})
	interval := tracker.DefaultInterval
	resp, err := client.Announce(ctx, tracker.Announce{
		RootHash: rootHash, Addr: addr, Event: tracker.EventStarted, Complete: true,
	})
	if err != nil {
		fmt.Fprintf(out, "tracker %s announce failed (seeding continues, will retry): %v\n", client.BaseURL, err)
	} else {
		interval = clampInterval(resp.IntervalSeconds)
		fmt.Fprintf(out, "announced to tracker %s as %s (%d complete, %d incomplete in swarm)\n",
			client.BaseURL, addr, resp.Complete, resp.Incomplete)
	}
	go func() {
		defer close(done)
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				stopCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_, _ = client.Announce(stopCtx, tracker.Announce{
					RootHash: rootHash, Addr: addr, Event: tracker.EventStopped,
				})
				return
			case <-ticker.C:
				if _, err := client.Announce(ctx, tracker.Announce{
					RootHash: rootHash, Addr: addr, Complete: true,
				}); err != nil && ctx.Err() == nil {
					fmt.Fprintf(out, "tracker %s re-announce failed (will retry): %v\n", client.BaseURL, err)
				}
			}
		}
	}()
	return func() {
		select {
		case <-done:
		case <-time.After(6 * time.Second):
		}
	}
}

// clampInterval keeps a tracker's requested re-announce interval in
// a sane range, whatever the tracker claims.
func clampInterval(seconds int) time.Duration {
	d := time.Duration(seconds) * time.Second
	if d < 5*time.Second {
		return 5 * time.Second
	}
	if d > 5*time.Minute {
		return 5 * time.Minute
	}
	return d
}

// resolveMagnetManifest turns a magnet link into a validated
// manifest. A manifest cached in the piece store by an earlier get
// wins (resume must not need the network just to re-learn the piece
// table); otherwise the manifest is fetched from a peer — explicit
// or link peers first, tracker-discovered peers when the link only
// carries trackers — and cached for next time. The fetched manifest
// is verified against the link's root hash inside FetchManifest, so
// no peer can substitute different content. It also returns any
// tracker-discovered peers so the download can reuse them.
func resolveMagnetManifest(out io.Writer, link *magnet.Link, peers, trackers, dhtBoot []string, dhtKnown, dir string, trusted []string, blocked *blocklist.List) (*manifest.Manifest, []string, error) {
	storeDir := dir
	if storeDir == "" {
		storeDir = filepath.Join(".p2p-share", link.RootHash[:12])
	}
	cachePath := filepath.Join(storeDir, "manifest.json")
	if m, err := manifest.Load(cachePath); err == nil && m.RootHash == link.RootHash &&
		m.RequireTrustedSigner(trusted) == nil {
		// A cached manifest that fails the trust requirement
		// (e.g. cached unsigned before the link gained a pin)
		// is not used; a signed copy is fetched instead.
		fmt.Fprintf(out, "using cached manifest for %s (root %s)\n", m.Name, m.RootHash)
		return m, nil, nil
	}
	var discovered []string
	if len(peers) == 0 && len(trackers) > 0 {
		var err error
		discovered, err = discoverFromTrackers(out, trackers, link.RootHash)
		if err != nil {
			return nil, nil, err
		}
		fmt.Fprintf(out, "tracker returned %d peer(s)\n", len(discovered))
		peers = discovered
	}
	if len(peers) == 0 && (len(dhtBoot) > 0 || dhtKnown != "") {
		var err error
		discovered, err = discoverFromDHT(out, dhtBoot, dhtKnown, link.RootHash)
		if err != nil {
			return nil, nil, err
		}
		fmt.Fprintf(out, "dht returned %d peer(s)\n", len(discovered))
		peers = discovered
	}
	if len(peers) == 0 {
		return nil, nil, fmt.Errorf("magnet link has no peers or trackers and no manifest is cached; pass -peer, -tracker, -dht or -dht-known")
	}
	fmt.Fprintf(out, "fetching manifest for root %s from %d peer(s)\n", link.RootHash, len(peers))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	m, err := swarm.FetchManifestWithBlocklist(ctx, link.RootHash, peers, swarm.DefaultMetadataTimeout, blocked)
	if err != nil {
		return nil, nil, err
	}
	if err := m.RequireTrustedSigner(trusted); err != nil {
		// Never cache a manifest that failed the trust check:
		// the next run must not inherit it as "already fetched".
		return nil, nil, err
	}
	fmt.Fprintf(out, "manifest fetched: %s (%d pieces, %d bytes)\n", m.Name, len(m.Pieces), m.Size)
	if err := os.MkdirAll(storeDir, 0o755); err == nil {
		// Best effort: a cache write failure must not fail a
		// download that can proceed without it.
		_ = m.Save(cachePath)
	}
	return m, discovered, nil
}

// discoverFromDHT joins the DHT through the bootstrap nodes —
// explicit -dht addresses, nodes saved in the known-nodes file,
// or both — with a short-lived node and looks up who announced
// rootHash. The table it builds is saved back to the file, so
// the next run can rejoin with no bootstrap address at all. The
// addresses come back untrusted, like a tracker's: piece hashes
// still decide what is accepted.
func discoverFromDHT(out io.Writer, bootstraps []string, knownPath, rootHash string) ([]string, error) {
	root, err := dht.ParseID(rootHash)
	if err != nil {
		return nil, err
	}
	node, err := dht.Listen(":0")
	if err != nil {
		return nil, err
	}
	defer node.Close()
	knownAddrs := loadKnownNodes(out, node, knownPath)
	join := mergePeers(bootstraps, knownAddrs)
	if len(join) == 0 {
		return nil, fmt.Errorf("dht discovery: no bootstrap nodes and no known nodes in %q", knownPath)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := node.Bootstrap(ctx, join); err != nil {
		return nil, err
	}
	peers, err := node.LookupPeers(ctx, root)
	saveKnownNodes(out, node, knownPath)
	return peers, err
}

// discoverPeers asks a tracker which peers serve rootHash. The
// leecher announces query-only (no address): it is not listening,
// so it must not be handed to other peers as dialable.
func discoverPeers(trackerURL, rootHash string) ([]string, error) {
	client, err := tracker.NewClient(trackerURL)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	resp, err := client.Announce(ctx, tracker.Announce{RootHash: rootHash})
	if err != nil {
		return nil, err
	}
	return resp.Peers, nil
}

// mergePeers unions explicit -peer flags with tracker-discovered
// peers, explicit first, duplicates removed.
func mergePeers(explicit, discovered []string) []string {
	seen := make(map[string]bool, len(explicit)+len(discovered))
	merged := make([]string, 0, len(explicit)+len(discovered))
	for _, list := range [][]string{explicit, discovered} {
		for _, peer := range list {
			if peer == "" || seen[peer] {
				continue
			}
			seen[peer] = true
			merged = append(merged, peer)
		}
	}
	return merged
}

// wantedOrAll expands a nil wanted set (full download) to every
// piece index, for counting what is missing.
func wantedOrAll(wanted []int, total int) []int {
	if wanted != nil {
		return wanted
	}
	all := make([]int, total)
	for i := range all {
		all[i] = i
	}
	return all
}
