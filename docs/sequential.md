# Sequential download

`get -sequential` fetches pieces in index order, lowest first,
instead of the default rarest-first. Implemented in
`internal/swarm/picker.go` (the `Sequential` strategy) and selected
through `DownloadOptions.Sequential`.

## Why

Rarest-first is best for the swarm but worst for previewing: the
pieces land in availability order, so the start of the file may be
the last thing to arrive. Sequential mode trades swarm health for a
usable prefix — the beginning of a video, archive or disk image
lands first and can be opened or streamed while the tail is still
downloading. It is opt-in for exactly that reason; the default
stays rarest-first.

## How it interacts

- **Peers and web seeds alike.** Both claim pieces through the same
  picker, so web-seed range fetches also start from the beginning.
  A piece already in flight from a peer is skipped by web-seed
  workers (and vice versa), never duplicated outside endgame.
- **Gaps do not stall.** Candidates are only pieces some connected
  source claims. If nobody holds piece 3 yet, the lowest offered
  piece is fetched instead of waiting; piece 3 is picked up as soon
  as a peer announces it.
- **Selective download composes.** With `-only`, the wanted pieces
  are fetched lowest-first; unwanted pieces are never requested.
- **Timeouts and endgame are unchanged.** A slow peer's piece is
  still freed after `-request-timeout`, and endgame still
  duplicate-requests the tail — in sequential mode that tail is
  simply the highest indexes. `-no-endgame` still opts out.
- **Resume composes.** Pieces already in the store (and partial
  pieces, see [partial-resume.md](partial-resume.md)) are kept; the
  next run continues from the lowest missing piece.

## The trade-off, plainly

Every sequential leecher asks for the same pieces in the same
order, so scarce tail pieces are copied last and a seeder leaving
early can take them with it. Use sequential when you want the
prefix; use the default when you want the download — and the
swarm — to finish as reliably as possible.
