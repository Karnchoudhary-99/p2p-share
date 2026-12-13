// Command p2p-share shares files peer-to-peer, BitTorrent-style.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"time"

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
		return fmt.Errorf("usage: p2p-share <manifest|show|verify|seed|get|tracker> ...")
	}
	switch args[0] {
	case "manifest":
		return cmdManifest(args[1:], out)
	case "show":
		return cmdShow(args[1:], out)
	case "verify":
		return cmdVerify(args[1:], out)
	case "seed":
		return cmdSeed(args[1:], out)
	case "get":
		return cmdGet(args[1:], out)
	case "tracker":
		return cmdTracker(args[1:], out)
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

// manifest <file> [-piece-size N] [-o out.json] writes a piece manifest.
func cmdManifest(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("manifest", flag.ContinueOnError)
	pieceSize := fs.Int64("piece-size", manifest.DefaultPieceSize, "piece size in bytes")
	output := fs.String("o", "", "output manifest path (default <file>.manifest.json)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: p2p-share manifest [-piece-size N] [-o out] <file>")
	}
	m, err := manifest.Build(fs.Arg(0), *pieceSize)
	if err != nil {
		return err
	}
	dest := *output
	if dest == "" {
		dest = fs.Arg(0) + ".manifest.json"
	}
	if err := m.Save(dest); err != nil {
		return err
	}
	fmt.Fprintf(out, "%s: %d bytes, %d pieces of %d, root %s\nmanifest written to %s\n",
		m.Name, m.Size, len(m.Pieces), m.PieceSize, m.RootHash, dest)
	return nil
}

// show <manifest.json> prints a manifest summary.
func cmdShow(args []string, out io.Writer) error {
	if len(args) != 1 {
		return fmt.Errorf("usage: p2p-share show <manifest.json>")
	}
	m, err := manifest.Load(args[0])
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "name: %s\nsize: %d\npiece_size: %d\npieces: %d\nroot_hash: %s\n",
		m.Name, m.Size, m.PieceSize, len(m.Pieces), m.RootHash)
	return nil
}

// verify <manifest.json> <file> checks every piece of file.
func cmdVerify(args []string, out io.Writer) error {
	if len(args) != 2 {
		return fmt.Errorf("usage: p2p-share verify <manifest.json> <file>")
	}
	m, err := manifest.Load(args[0])
	if err != nil {
		return err
	}
	f, err := os.Open(args[1])
	if err != nil {
		return err
	}
	defer f.Close()
	for _, p := range m.Pieces {
		buf := make([]byte, p.Length)
		if _, err := f.ReadAt(buf, p.Offset); err != nil {
			return fmt.Errorf("piece %d: %w", p.Index, err)
		}
		if !m.VerifyPiece(p.Index, buf) {
			return fmt.Errorf("piece %d hash mismatch", p.Index)
		}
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
	if dir == "" {
		dir = defaultStoreDir(m)
	}
	st, err := store.Open(dir, m)
	if err != nil {
		return nil, err
	}
	return swarm.New(m, st)
}

// seed [-addr host:port] [-dir pieces] <manifest.json> <file> imports
// file into the piece store (verifying every piece against the
// manifest) and serves it to peers until interrupted.
func cmdSeed(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("seed", flag.ContinueOnError)
	addr := fs.String("addr", ":6881", "listen address")
	dir := fs.String("dir", "", "piece store directory (default .p2p-share/<root>)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return fmt.Errorf("usage: p2p-share seed [-addr host:port] [-dir pieces] <manifest.json> <file>")
	}
	node, err := openNode(fs.Arg(0), *dir)
	if err != nil {
		return err
	}
	if err := node.Store().ImportFile(fs.Arg(1)); err != nil {
		return err
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		return err
	}
	m := node.Manifest()
	fmt.Fprintf(out, "seeding %s (%d pieces, root %s) on %s — Ctrl-C to stop\n",
		m.Name, len(m.Pieces), m.RootHash, ln.Addr())
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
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
				fmt.Fprintf(out, "peers %d, uploaded %s, downloaded %s\n",
					len(s.Peers), humanBytes(s.Uploaded), humanBytes(s.Downloaded))
			}
		}
	}()
	if err := node.Serve(ctx, ln); err != nil && !errors.Is(err, context.Canceled) {
		return err
	}
	s := node.Stats()
	fmt.Fprintf(out, "stopped: uploaded %s, downloaded %s\n",
		humanBytes(s.Uploaded), humanBytes(s.Downloaded))
	return nil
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

// peerList collects repeated -peer flags.
type peerList []string

func (p *peerList) String() string { return fmt.Sprint([]string(*p)) }
func (p *peerList) Set(v string) error {
	*p = append(*p, v)
	return nil
}

// get -peer host:port [-peer ...] [-o out] [-dir pieces] <manifest.json>
// downloads every missing piece rarest-first from the given peers and
// assembles the file. Pieces already in the store are kept, so an
// interrupted get resumes where it left off.
func cmdGet(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("get", flag.ContinueOnError)
	var peers peerList
	fs.Var(&peers, "peer", "peer address host:port (repeatable)")
	output := fs.String("o", "", "output path (default the manifest's file name)")
	dir := fs.String("dir", "", "piece store directory (default .p2p-share/<root>)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return fmt.Errorf("usage: p2p-share get -peer host:port [-peer ...] [-o out] [-dir pieces] <manifest.json>")
	}
	node, err := openNode(fs.Arg(0), *dir)
	if err != nil {
		return err
	}
	m := node.Manifest()
	dest := *output
	if dest == "" {
		// The manifest is untrusted input: never let its name walk
		// out of the current directory.
		dest = filepath.Base(m.Name)
		if dest == "." || dest == ".." || dest == string(filepath.Separator) {
			return fmt.Errorf("manifest name %q is not a safe output name; pass -o", m.Name)
		}
	}
	if !node.Store().Complete() {
		if len(peers) == 0 {
			return fmt.Errorf("no -peer given and %d of %d pieces are missing",
				len(node.Store().Missing()), len(m.Pieces))
		}
		fmt.Fprintf(out, "downloading %s: %d/%d pieces held, %d peer(s)\n",
			m.Name, node.Store().Count(), len(m.Pieces), len(peers))
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		start := time.Now()
		err := node.Download(ctx, peers, swarm.DownloadOptions{
			OnProgress: func(have, total int) {
				fmt.Fprintf(out, "\r%d/%d pieces", have, total)
			},
		})
		fmt.Fprintln(out)
		if err != nil {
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
	}
	if err := node.Store().Assemble(dest); err != nil {
		return err
	}
	fmt.Fprintf(out, "done: %s (%d bytes, root %s)\n", dest, m.Size, m.RootHash)
	return nil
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
