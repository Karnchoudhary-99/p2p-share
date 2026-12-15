package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
	"github.com/Karnchoudhary-99/p2p-share/internal/store"
)

// check [-dir pieces] [-repair] [-json] <manifest.json> deep-checks
// the local piece store against the manifest: every held piece is
// re-hashed, partials are replayed, and clutter is named. Presence
// alone is what get/seed trust day to day, so this is how silent
// on-disk corruption is found before it fails an assembly or a peer
// request. An incomplete but undamaged store is a progress report
// and exits 0; damage exits non-zero so scripts can gate on it.
// -repair removes exactly what the audit proved bad (corrupt pieces,
// stale/unusable partials, leftover temp files), truncates torn
// partial tails, and re-checks; orphan files are never deleted.
func cmdCheck(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("check", flag.ContinueOnError)
	dir := flags.String("dir", "", "piece store directory (default .p2p-share/<root>)")
	repair := flags.Bool("repair", false, "remove corrupt pieces, stale/unusable partials and temp files, then re-check")
	asJSON := flags.Bool("json", false, "print the audit report as JSON")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 1 {
		return fmt.Errorf("usage: p2p-share check [-dir pieces] [-repair] [-json] <manifest.json>")
	}
	m, err := manifest.Load(flags.Arg(0))
	if err != nil {
		return err
	}
	storeDir := *dir
	if storeDir == "" {
		storeDir = defaultStoreDir(m)
	}
	// A store that was never created is simply 0% downloaded;
	// checking must not create it as a side effect.
	if _, err := os.Stat(storeDir); errors.Is(err, fs.ErrNotExist) {
		rep := &store.AuditReport{
			Dir:         storeDir,
			TotalPieces: len(m.Pieces),
			Missing:     make([]int, 0, len(m.Pieces)),
			Corrupt:     []store.CorruptPiece{},
			Partials:    []store.PartialAudit{},
			TempFiles:   []string{},
			Orphans:     []string{},
		}
		for i := range m.Pieces {
			rep.Missing = append(rep.Missing, i)
		}
		return emitCheck(out, m, rep, nil, nil, *asJSON)
	}
	st, err := store.Open(storeDir, m)
	if err != nil {
		return err
	}
	if !*repair {
		rep, err := st.Audit()
		if err != nil {
			return err
		}
		return emitCheck(out, m, rep, nil, nil, *asJSON)
	}
	before, res, err := st.Repair()
	if err != nil {
		return err
	}
	after, err := st.Audit()
	if err != nil {
		return err
	}
	return emitCheck(out, m, before, res, after, *asJSON)
}

// checkOutput is the -json shape: the audit, plus repair detail and
// the post-repair audit when -repair ran.
type checkOutput struct {
	Audit  *store.AuditReport  `json:"audit"`
	Repair *store.RepairResult `json:"repair,omitempty"`
	After  *store.AuditReport  `json:"after,omitempty"`
}

func emitCheck(out io.Writer, m *manifest.Manifest, rep *store.AuditReport, res *store.RepairResult, after *store.AuditReport, asJSON bool) error {
	final := rep
	if after != nil {
		final = after
	}
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		if err := enc.Encode(checkOutput{Audit: rep, Repair: res, After: after}); err != nil {
			return err
		}
	} else {
		printAudit(out, m, rep)
		if res != nil {
			for _, idx := range res.RemovedCorrupt {
				fmt.Fprintf(out, "repair: removed corrupt piece %d (will be re-fetched)\n", idx)
			}
			for _, idx := range res.RemovedPartials {
				fmt.Fprintf(out, "repair: removed unusable partial for piece %d\n", idx)
			}
			for _, idx := range res.TruncatedPartials {
				fmt.Fprintf(out, "repair: truncated torn tail of partial for piece %d\n", idx)
			}
			for _, name := range res.RemovedTempFiles {
				fmt.Fprintf(out, "repair: removed leftover temp file %s\n", name)
			}
			if len(res.RemovedCorrupt)+len(res.RemovedPartials)+len(res.TruncatedPartials)+len(res.RemovedTempFiles) == 0 {
				fmt.Fprintln(out, "repair: nothing to fix")
			}
			fmt.Fprintf(out, "after repair: %d/%d pieces verified (%.1f%%)\n",
				after.Held, after.TotalPieces, after.Percent())
		}
	}
	if !final.Healthy() {
		return fmt.Errorf("piece store %s is damaged (run with -repair to remove the bad files)", final.Dir)
	}
	return nil
}

func printAudit(out io.Writer, m *manifest.Manifest, rep *store.AuditReport) {
	fmt.Fprintf(out, "%s: %d/%d pieces verified (%.1f%%, %d/%d bytes) in %s\n",
		m.Name, rep.Held, rep.TotalPieces, rep.Percent(), rep.BytesHeld, m.Size, rep.Dir)
	if len(rep.Missing) > 0 {
		fmt.Fprintf(out, "missing: %d pieces %v\n", len(rep.Missing), rep.Missing)
	}
	for _, c := range rep.Corrupt {
		fmt.Fprintf(out, "corrupt: piece %d (%s)\n", c.Index, c.Reason)
	}
	for _, p := range rep.Partials {
		if p.Usable {
			line := fmt.Sprintf("partial: piece %d, %d/%d blocks of %d bytes saved", p.Index, p.Blocks, p.TotalBlocks, p.BlockSize)
			if p.TornTail {
				line += " (torn tail from an interrupted append)"
			}
			fmt.Fprintln(out, line)
		} else {
			fmt.Fprintf(out, "partial: piece %d unusable (%s)\n", p.Index, p.Reason)
		}
	}
	for _, name := range rep.TempFiles {
		fmt.Fprintf(out, "temp: %s (leftover from an interrupted write)\n", name)
	}
	for _, name := range rep.Orphans {
		fmt.Fprintf(out, "orphan: %s (not part of this store; left alone)\n", name)
	}
	switch {
	case rep.Complete() && rep.Healthy():
		fmt.Fprintln(out, "ok: store complete and verified")
	case rep.Healthy():
		fmt.Fprintln(out, "ok: store undamaged, download incomplete")
	default:
		fmt.Fprintln(out, "damaged: see above")
	}
}
