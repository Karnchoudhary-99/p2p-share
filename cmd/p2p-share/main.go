// Command p2p-share shares files peer-to-peer, BitTorrent-style.
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
)

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string, out io.Writer) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: p2p-share <manifest|show|verify> ...")
	}
	switch args[0] {
	case "manifest":
		return cmdManifest(args[1:], out)
	case "show":
		return cmdShow(args[1:], out)
	case "verify":
		return cmdVerify(args[1:], out)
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
