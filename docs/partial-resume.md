# Partial-piece resume

Block requests ([block-requests.md](block-requests.md)) made
progress *inside* a piece survive a peer leaving. Partial resume
makes it survive the **process** leaving: every block a download
accepts is appended to a partial file in the piece store, so an
interrupted `get` — Ctrl-C, kill, crash, laptop lid — resumes
mid-piece next run instead of re-fetching blocks it already had.
Implemented in `internal/store/partial.go` (format) and
`internal/swarm/blocks.go` (preload + persist).

## How it works

- On each newly accepted block, the download appends one record to
  `.p2p-share/<root>/<index>.partial` before asking for more. The
  append is a single write of that block, however large the piece —
  persisting never rewrites blocks already saved.
- At download start, before dialling anyone, partials for wanted,
  not-yet-held pieces are loaded and seeded into the partial
  assemblies. The first claim on a half-fetched piece asks only for
  its missing blocks. `get` reports the reused count
  (`partial resume: N block(s) reused from an earlier run`), and
  `Stats.BlocksResumed` carries it.
- When the verified piece lands, `Put` deletes its partial file.
  When an assembly fails its hash, the partial is deleted with it,
  so corrupt blocks are never resumed into the re-fetch.
- `-no-partial-resume` (or `DownloadOptions.NoPartialResume`)
  turns both directions off: nothing is written, saved partials are
  ignored (and left on disk untouched).

## Format

All integers big-endian:

```
magic "PSPART01" | blockSize u32 | pieceLen u32 |
then one record per block: begin u32 | length u32 | data
```

Files are created `0600`. Only blocks actually received are stored,
so a partial costs roughly the bytes already downloaded.

## Trust and failure handling

A partial is **not** a verified piece. Its blocks are exactly as
untrusted as blocks still in memory: the assembled piece must pass
the manifest hash before anything is stored, and a failure discards
the whole assembly. Two consequences are handled explicitly:

- **No peer is blamed for a resumed block.** Normally a hash
  failure with a single contributing peer proves that peer corrupt
  and drops it. If some blocks came from disk, their sender is
  unknown, so nobody is dropped — the piece is simply re-fetched.
- **Anything unusable is discarded, not trusted.** A partial saved
  under a different `-block-size` (its blocks do not line up with
  the new grid), a corrupt or tampered file, an off-grid record, or
  a piece that has since landed whole: the file is deleted and the
  piece fetched fresh. Discarding costs a re-fetch, never
  correctness.

A crash mid-append leaves a truncated final record. Loading ignores
it, keeps the complete records before it, and truncates the torn
tail so later appends stay aligned. Appends are not fsynced: this
survives the process dying, which is the interruption resume exists
for, not power loss.

Persistence failures (full disk, read-only store) are counted in
`Stats.PartialSaveFailures` and reported by `get`, never fatal: a
download that is progressing must not die because its resume file
could not be written.

## Limits

- Resume is per block grid: changing `-block-size` between runs
  discards saved partials (whole held pieces are unaffected).
- Whole-piece downloads (`-no-blocks`, or legacy peers) have no
  partial progress to persist; resume still works at piece
  granularity, as it always has.
- A partial for a piece outside a selective download's wanted set
  is left on disk untouched, ready for a later, wider `get`.

Demo: `bash examples/demo-partial-resume.sh` — a bandwidth-capped
download is killed mid-piece and the second run resumes from the
persisted blocks.
