# Changelog

All notable changes to p2p-share, newest first. The project was built
13–18 December 2026 as project #44 of the portfolio program; each entry
landed as its own pull request with tests and, where noted, a spec in
`docs/` and a runnable demo in `examples/`.

## 2026-12-18 — complete

- Self-review on a fresh clone: `go vet` and `gofmt` clean, no TODO or
  FIXME stubs, no secrets, MIT license, end-to-end demo verified
  byte-identical. Repository flipped public.

## 2026-12-17

- `version` subcommand (also `-version`/`--version`) reporting release
  version, source commit and toolchain, with `-json` support.
- Fuzz targets for every untrusted-input parser (magnet links, peer
  manifests, wire frames, handshakes, gossiped addresses, blocklists,
  tracker announces) held to never-panic and round-trip invariants.
- JSON output: `manifest`/`show`/`verify`/`check`/`magnet`/`keygen`/
  `sign` accept `-json` and print exactly one JSON document.
- Safe output: `get` refuses to overwrite a path that is not already
  exactly the expected content (`-force` overrides); assembly is atomic
  per file.
- Download progress: exact bytes, percent, smoothed speed and ETA on
  one throttled line; `-quiet` for scripts.
- Peer bans: an address caught sending a hash-failing piece is banned
  by IP for an hour, refused before the handshake both ways.

## 2026-12-16

- IP blocklist with CIDR/range entries and `!` allow exceptions,
  enforced before the handshake in both directions.
- Inbound connection limits: total and per-IP caps reserved before the
  handshake, so silent sockets cannot crowd out honest leechers.
- Multiple trackers: seeders announce to all, leechers ask all in
  parallel and merge deduped peer lists.
- Seed goals: `seed -until-ratio`/`-seed-time`, `get -seed-after`.
- Signed manifests: Ed25519 publisher signatures, `keygen`/`sign`,
  `-trusted-key` enforcement, magnet links pin the signer as `x.pk`.
- Sequential download for previewing/streaming the start of a file.
- Store check and repair: `check` re-hashes held pieces and replays
  partials; `-repair` removes only what the audit proved bad.

## 2026-12-15

- Partial-piece resume: accepted blocks persist in the piece store, so
  an interrupted download resumes mid-piece.
- Block requests: 16 KiB blocks from capable peers, partial pieces
  survive a peer leaving, pieces over the 16 MiB wire cap servable.
- DHT maintenance: routing-table refresh and a known-nodes file, so
  restarts rejoin with no bootstrap address.
- Peer exchange, bandwidth limits and web seeds.

## 2026-12-14

- Trackerless discovery: Kademlia-style DHT over UDP with token-bound
  announces.
- Magnet links with metadata exchange verified against the link root.
- Selective download of named files/directories from a tree.
- Multi-file manifests: a whole directory tree as one swarm.

## 2026-12-13

- Tit-for-tat choking with optimistic unchoke and per-peer stats.
- Seeder/leecher over TCP with rarest-first selection; HTTP tracker.
- Peer wire protocol, piece store and piece manifest foundations.
