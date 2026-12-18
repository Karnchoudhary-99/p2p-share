# p2p-share

BitTorrent-like peer-to-peer file sharing in Go — project #44 of the
portfolio program. Files are split into fixed-size pieces, every piece is
SHA-256 verified against a manifest, and peers exchange pieces they are
missing until each peer can reassemble and verify the whole file.

> **Status:** complete (2026-12-13 – 2026-12-18). Standard library only;
> 402 test and fuzz functions, CI green, every feature below has a
> runnable demo under `examples/` and a spec under `docs/` where noted.

## Roadmap

- [x] Project scaffold (Go module, README roadmap, license, gitignore, CI)
- [x] Piece manifest: chunking, per-piece SHA-256, root hash, JSON save/load
- [x] Piece store: verified put/get, bitfield of held pieces
- [x] Peer wire protocol: handshake, bitfield, request/piece messages
      (spec: [docs/protocol.md](docs/protocol.md))
- [x] Seeder and leecher over TCP with rarest-first piece selection
- [x] CLI: `manifest`/`show`/`verify`/`seed`/`get`/`tracker`
- [x] Tit-for-tat choking (top-4 by throughput + optimistic unchoke),
      per-peer transfer stats
- [x] Peer discovery via HTTP tracker (announce/refresh/stopped,
      expiry; spec: [docs/tracker.md](docs/tracker.md))
- [x] End-to-end demo script (`examples/demo.sh`)
- [x] Request timeouts per piece, endgame mode
      (spec: [docs/download.md](docs/download.md))
- [x] Multi-file manifests: share a whole directory tree as one
      swarm (spec: [docs/multi-file.md](docs/multi-file.md))
- [x] Selective download: `get -only <path>` fetches just the named
      files/directories of a tree
      (spec: [docs/selective-download.md](docs/selective-download.md))
- [x] Magnet links: share one URI instead of the manifest file; the
      leecher fetches the manifest from a peer and verifies it
      against the link's root hash (spec: [docs/magnet.md](docs/magnet.md))
- [x] Trackerless discovery: Kademlia-style DHT over UDP —
      seeders announce to the nodes closest to the root hash,
      leechers look them up there (spec: [docs/dht.md](docs/dht.md))
- [x] Web seeds: pieces range-fetched from a plain HTTP(S) server
      alongside or instead of peers, hash-verified like any piece;
      magnet links carry them as `ws` hints
      (spec: [docs/web-seed.md](docs/web-seed.md))
- [x] Bandwidth limits: `-max-upload`/`-max-download` token-bucket
      caps shared across all peers (spec: [docs/bandwidth.md](docs/bandwidth.md))
- [x] Peer exchange: connected peers gossip listen addresses, so
      one starting peer finds the whole swarm with no tracker or
      DHT (spec: [docs/peer-exchange.md](docs/peer-exchange.md))
- [x] DHT maintenance: routing-table refresh (ping stale contacts,
      explore stale buckets) and a known-nodes file, so restarts
      rejoin with no bootstrap address (spec: [docs/dht.md](docs/dht.md))
- [x] Block requests: pieces fetched in 16 KiB blocks from peers
      that advertise the capability, partial pieces survive a peer
      leaving, pieces over the 16 MiB wire cap become servable
      (spec: [docs/block-requests.md](docs/block-requests.md))
- [x] Partial-piece resume: accepted blocks are persisted in the
      piece store, so an interrupted `get` resumes mid-piece
      instead of re-fetching blocks it already had
      (spec: [docs/partial-resume.md](docs/partial-resume.md))
- [x] Store check and repair: `check` re-hashes every held piece,
      replays partials and names clutter; `-repair` removes only
      what the audit proved bad (spec: [docs/store-check.md](docs/store-check.md))
- [x] Sequential download: `get -sequential` fetches pieces in
      order so the start of the file lands first, for previewing
      or streaming (spec: [docs/sequential.md](docs/sequential.md))
- [x] Signed manifests: Ed25519 publisher signatures, `keygen`/`sign`,
      `-trusted-key` enforcement in `get`/`seed`, and magnet links
      pin their signer as `x.pk`
      (spec: [docs/signed-manifests.md](docs/signed-manifests.md))
- [x] Seed goals: `seed -until-ratio`/`-seed-time` stop seeding
      gracefully on their own, and `get -seed-after` keeps serving
      after the download until its goal
      (spec: [docs/seed-goals.md](docs/seed-goals.md))
- [x] Multiple trackers: `-tracker` repeatable on `seed`/`get`,
      seeders announce to all, leechers ask all and merge the
      peer lists, one dead tracker hides nobody
      (spec: [docs/multi-tracker.md](docs/multi-tracker.md))
- [x] Inbound connection limits: total and per-IP caps enforced
      before the handshake, so a silent-socket flood cannot crowd
      out honest leechers (spec: [docs/connection-limits.md](docs/connection-limits.md))
- [x] IP blocklist: `-blocklist file` of addresses, networks and
      ranges (with `!` allow exceptions) refused before the
      handshake in both directions (spec: [docs/blocklist.md](docs/blocklist.md))
- [x] Peer bans: an address caught sending a piece that fails
      its hash is banned by IP for an hour (`-ban-corrupt` tunes
      or disables it), refused before the handshake in both
      directions and kept out of peer exchange
      (spec: [docs/peer-bans.md](docs/peer-bans.md))
- [x] Download progress: exact bytes, percent, smoothed speed
      and ETA on one throttled line; `-quiet` for scripts
      (spec: [docs/progress.md](docs/progress.md))
- [x] Safe output: `get` refuses to overwrite an existing path
      that is not already exactly the expected content (`-force`
      overrides), checked before downloading; assembly is atomic
      per file, so a failure never truncates a previous output
      (spec: [docs/safe-output.md](docs/safe-output.md))
- [x] JSON output: `manifest`/`show`/`verify`/`check`/`magnet`/
      `keygen`/`sign` accept `-json` and print exactly one JSON
      document for scripts (spec: [docs/json-output.md](docs/json-output.md))
- [x] Fuzzing: every untrusted-input parser (magnet links,
      manifests from peers, wire frames, handshakes, gossiped
      addresses, blocklists, tracker announces) has a fuzz target
      held to never-panic + round-trip invariants
      (spec: [docs/fuzzing.md](docs/fuzzing.md))
- [x] Version command: `version` (also `-version`/`--version`)
      prints the release version, source commit and toolchain;
      `-json` like the other reporting commands
- [x] Self-review checklist + public flip

## Design notes

- A manifest is the only thing a leecher must obtain out of band; piece
  hashes inside it make every transfer self-verifying, so a corrupt or
  malicious piece is detected and discarded, never written to the output.
  A magnet link ([docs/magnet.md](docs/magnet.md)) shrinks that to one
  URI naming the root hash (plus optional tracker/peer hints): the
  leecher fetches the manifest from a peer, accepts it only if it
  validates and hashes to the link's root — substitution is impossible
  — and caches it in the piece store, so resuming needs no network.
- A directory shares as one swarm ([docs/multi-file.md](docs/multi-file.md)):
  the manifest lists every file, pieces are cut from the concatenated
  stream (a piece may span two files), and the root hash binds the
  file table, so renaming a file is a different swarm. File paths in
  a manifest must be safe relative paths — a crafted manifest cannot
  write outside the download directory.
- Piece size defaults to 256 KiB; the last piece may be short.
- Downloads are rarest-first across all connected peers (at most 4
  requests in flight per peer, a piece requested from one peer at a
  time), stored pieces are announced with `have`, and leechers serve
  what they hold. A peer that sends a corrupt piece, disconnects, or
  goes silent is dropped and its in-flight pieces are re-requested
  from the remaining peers. Pieces persist in `.p2p-share/<root>/`,
  so an interrupted `get` resumes.
- A slow peer cannot hold the tail hostage
  ([docs/download.md](docs/download.md)): a request unanswered for
  30 s (`-request-timeout`) frees its piece for another peer, and
  once every missing piece is in flight, endgame mode
  duplicate-requests the remainder — first copy wins, the rest are
  cancelled (`-no-endgame` opts out). `get` reports timeouts,
  duplicates and cancels when any happen.
- Upload slots are tit-for-tat: interested peers are re-ranked every
  10 s by recent throughput and only the top 4 (plus one rotating
  optimistic peer) stay unchoked — seeders favour fast downloaders,
  leechers favour peers that upload to them. `get` and `seed` report
  transferred bytes when they finish.
- Discovery is a small HTTP tracker ([docs/tracker.md](docs/tracker.md)):
  seeders announce their address under the manifest root hash and
  refresh before the TTL, leechers query and dial what they get back.
  The tracker is untrusted — worst case it returns a useless address;
  piece hashes still decide what is accepted — and optional: direct
  `-peer` connections work with no tracker at all, and a tracker
  outage never stops a seeder or a download that has explicit peers.
  `-tracker` repeats: seeders announce to every tracker named
  and leechers ask every tracker and merge the answers
  ([docs/multi-tracker.md](docs/multi-tracker.md)), so a swarm
  split across trackers — or one tracker down — still finds
  itself.
- A swarm need not die when its seeders go offline
  ([docs/web-seed.md](docs/web-seed.md)): `get -webseed <url>`
  range-fetches pieces from a plain HTTP server hosting the file
  (or the concatenated tree stream), claiming only pieces no peer
  is fetching, so web and swarm complement each other. The seed is
  as untrusted as a peer — every piece is hash-verified — and a
  download can run on web seeds alone.
- Discovery need not involve a tracker at all
  ([docs/dht.md](docs/dht.md)): `seed -dht <bootstrap>` announces
  to the DHT nodes closest to the root hash and
  `get -dht <bootstrap>` finds the swarm there — a bare magnet
  link plus one bootstrap address is enough to fetch the
  manifest and the file. Announces require a token from
  `get_peers`, so a node can only announce an address it can
  receive replies at; like the tracker, the DHT is untrusted and
  piece hashes still decide what is accepted. Long-lived nodes
  refresh their routing tables (stale contacts pinged and
  evicted, stale buckets explored), and `-dht-known file`
  persists known nodes so a restarted seeder or leecher rejoins
  through them with no bootstrap address at all.
- A leecher need not take the whole tree
  ([docs/selective-download.md](docs/selective-download.md)):
  `get -only disc2 -only notes.txt` fetches only the pieces those
  files cover — boundary pieces shared with unselected neighbours
  whole, since pieces are the verification unit — and assembles
  exactly the selected files. The same piece store backs selective
  and full downloads, so widening the selection later resumes
  instead of restarting.
- A participant can be polite about bandwidth
  ([docs/bandwidth.md](docs/bandwidth.md)): `-max-upload 500KB` /
  `-max-download 2MiB` pace transfers through one token bucket per
  direction, shared across every peer and web seed — uploads wait
  before bytes hit the wire, downloads pace the request pipeline.
- Discovery can also ride the connections themselves
  ([docs/peer-exchange.md](docs/peer-exchange.md)): peers gossip
  listen addresses of other swarm members, a downloader dials
  newly learned ones (once each, capped by `-max-peers`), and
  `seed -peer` / `get -listen` make a node reachable for gossip.
  Gossiped addresses are untrusted hints like tracker results;
  `-no-pex` turns gossip off entirely for peers that only want
  to talk to addresses they chose.
- Pieces are fetched in blocks where the peer supports it
  ([docs/block-requests.md](docs/block-requests.md)): capability is
  negotiated in the handshake, a partial piece survives its peer
  leaving (the next peer is asked only for the missing blocks),
  and a piece larger than the 16 MiB message cap can still be
  served. Legacy peers are only ever asked whole.
- Partial progress also survives the process
  ([docs/partial-resume.md](docs/partial-resume.md)): every
  accepted block is appended to a `.partial` file in the piece
  store, and the next `get` resumes mid-piece from it. Resumed
  blocks are unverified until the assembled piece passes its hash,
  exactly like blocks in memory — a corrupt partial is discarded
  and re-fetched, and no peer is blamed for a block that came from
  disk. `-no-partial-resume` opts out.
- Presence is not proof ([docs/store-check.md](docs/store-check.md)):
  day to day a piece counts as held when its file exists, so silent
  on-disk corruption would only surface at assembly. `check`
  re-hashes every held piece (streamed), replays partials against
  their header grid and names temp/orphan clutter; damage exits
  non-zero, an incomplete-but-undamaged store is a progress report.
  `check -repair` removes exactly the proven-bad files — corrupt
  pieces are then re-fetched by the next `get` — truncates torn
  partial tails, and never deletes orphan files.
- Order is a choice ([docs/sequential.md](docs/sequential.md)):
  rarest-first by default, because scarce pieces should be copied
  before their holders leave; `get -sequential` fetches lowest
  piece first instead, so the start of the file lands first for
  previewing or streaming. Peers and web seeds follow the same
  order, gaps in what peers claim do not stall it, and the
  trade-off is stated plainly: sequential leechers all ask for the
  same pieces, so it is never the default.
- A manifest can prove who released it
  ([docs/signed-manifests.md](docs/signed-manifests.md)): an
  optional Ed25519 publisher signature (root hash and swarm
  identity unchanged) that validation checks everywhere a manifest
  is loaded or received, so a signed manifest altered after
  signing is rejected outright. `get`/`seed -trusted-key <hex>`
  require a named publisher, and a magnet link built from a signed
  manifest pins its signer as `x.pk` — the link then pins both the
  content and who released it, and a fetched manifest that fails
  the pin is refused and never cached.
- Seeding has an honourable stopping rule
  ([docs/seed-goals.md](docs/seed-goals.md)): `seed -until-ratio 2`
  serves until the content has been uploaded twice over (ratio is
  against content size, since a pure seeder downloads nothing),
  `-seed-time` caps the duration, and `get -seed-after` keeps a
  finished leecher in the swarm under the same goals instead of
  exiting with every piece it fetched. When a goal fires the
  listener closes, announces withdraw, and peers still downloading
  are let finish (30 s drain cap) rather than cut mid-transfer.
- A listener must not accept work without bound
  ([docs/connection-limits.md](docs/connection-limits.md)):
  inbound connections are capped in total (100) and per IP (20),
  the slot is reserved before the handshake so silent sockets
  count too, and over-cap arrivals are closed unhandshaken rather
  than queued. `-max-inbound`/`-max-inbound-per-ip` on `seed` and
  `get` tune or disable (`-1`) the caps; outbound dials are never
  counted, and refusals are reported in the run summary.
- Some addresses are never worth a connection
  ([docs/blocklist.md](docs/blocklist.md)): `-blocklist file` on
  `seed`/`get` lists IPs, networks and ranges to refuse — with
  `!addr` allow exceptions inside a blocked network — enforced
  before the handshake inbound (without consuming a connection-cap
  slot) and outbound (a blocked literal is never dialled; a
  hostname resolving into a blocked network is closed before the
  handshake), magnet manifest fetch included. A malformed list
  fails startup naming the line, and summaries count refusals.
- Corruption is proof, and proof has a memory
  ([docs/peer-bans.md](docs/peer-bans.md)): a peer caught sending
  a piece that fails its hash — requested, unsolicited, a corrupt
  duplicate, or a block assembly it alone contributed — is banned
  by IP for an hour (`-ban-corrupt`, `0` disables), refused
  pre-handshake inbound and outbound however its address was
  learned, and purged from peer exchange so re-gossip cannot
  launder it back in. Timeouts and protocol errors only drop;
  multi-contributor assemblies ban nobody, since the bad block
  cannot be attributed. Honest peers behind the same NAT address
  keep live connections but share the refusal until expiry —
  the stated cost of an IP ban.
- Progress is honest ([docs/progress.md](docs/progress.md)): `get`
  shows pieces, byte percent, exact bytes, smoothed speed and ETA
  on one throttled line. Bytes come from per-piece manifest
  lengths (the short final piece and selective subsets count
  exactly), resumed pieces never inflate the speed, and an
  unmeasurable rate shows `--/s ETA --` rather than a fabricated
  zero. `-quiet` drops the line for scripts; the summary stays.
- The output path is the user's, not the downloader's
  ([docs/safe-output.md](docs/safe-output.md)): before contacting
  any peer, `get` proves an existing output is already exactly
  the expected content — piece hashes for a file, byte comparison
  against held pieces for a tree — or refuses and names the
  clash; `-force` is the explicit override, `-o` the detour.
  Assembly writes a temporary sibling and renames it over the
  destination only once complete, per file for trees, so a piece
  corrupt on disk fails without truncating what was there.
  Unrelated files in an output tree are never touched.
- Scripts never parse human text
  ([docs/json-output.md](docs/json-output.md)): the reporting
  commands (`manifest`, `show`, `verify`, `check`, `magnet`,
  `keygen`, `sign`) accept `-json` and print exactly one JSON
  document — stable snake_case fields, lists as `[]` never null,
  optional fields absent rather than empty. Failure keeps both
  signals: `verify -json` on a corrupt file prints
  `{"ok": false, "error": ...}` and still exits non-zero.
  `keygen -json` carries only public material; the private seed
  never appears in output.
- The wire protocol ([docs/protocol.md](docs/protocol.md)) pins each
  connection to one manifest root hash in the handshake, frames every
  message with a length prefix (zero length = keep-alive), caps
  payloads at 16 MiB before allocating, and rejects malformed
  payloads — unknown types, wrong lengths, spare bitfield bits —
  whole rather than half-applying a peer's claims.

## Try it

```sh
go run ./cmd/p2p-share manifest -piece-size 64 -o examples/hello.manifest.json examples/hello.txt
go run ./cmd/p2p-share show examples/hello.manifest.json
go run ./cmd/p2p-share verify examples/hello.manifest.json examples/hello.txt

# Share it: seed in one terminal, download in another.
go run ./cmd/p2p-share seed -addr 127.0.0.1:6881 examples/hello.manifest.json examples/hello.txt
go run ./cmd/p2p-share get -peer 127.0.0.1:6881 -o hello-copy.txt examples/hello.manifest.json

# Or let a tracker do discovery — no -peer needed:
go run ./cmd/p2p-share tracker -addr 127.0.0.1:6969
go run ./cmd/p2p-share seed -tracker http://127.0.0.1:6969 examples/hello.manifest.json examples/hello.txt
go run ./cmd/p2p-share get -tracker http://127.0.0.1:6969 -o hello-copy.txt examples/hello.manifest.json

# Share a whole directory tree the same way:
go run ./cmd/p2p-share manifest -o album.manifest.json ./album
go run ./cmd/p2p-share seed -addr 127.0.0.1:6881 album.manifest.json ./album
go run ./cmd/p2p-share get -peer 127.0.0.1:6881 -o ./album-copy album.manifest.json

# Or fetch just part of a tree (repeatable; directories select all
# files under them; `show` lists each file's piece range):
go run ./cmd/p2p-share get -peer 127.0.0.1:6881 -only disc2 -o ./album-part album.manifest.json

# Or share a magnet link instead of the manifest file — the leecher
# fetches the manifest from a peer, verified against the link:
go run ./cmd/p2p-share magnet -peer 127.0.0.1:6881 examples/hello.manifest.json
go run ./cmd/p2p-share get -o hello-copy.txt 'magnet:?xt=urn:p2p-share:<root>&x.pe=127.0.0.1:6881'

# Or skip the tracker entirely — DHT discovery through one
# bootstrap node (any participant can be one):
go run ./cmd/p2p-share dht -addr 127.0.0.1:6882
go run ./cmd/p2p-share seed -dht 127.0.0.1:6882 examples/hello.manifest.json examples/hello.txt
go run ./cmd/p2p-share get -dht 127.0.0.1:6882 -o hello-copy.txt examples/hello.manifest.json

# Save known DHT nodes and rejoin through them next time —
# no bootstrap address needed after the first run:
go run ./cmd/p2p-share get -dht 127.0.0.1:6882 -dht-known known.json -o hello-copy.txt examples/hello.manifest.json
go run ./cmd/p2p-share get -dht-known known.json -o hello-copy2.txt examples/hello.manifest.json

# Or let peer exchange find the swarm — one peer is enough.
# A leecher that listens can introduce the next leecher:
go run ./cmd/p2p-share get -peer 127.0.0.1:6881 -listen 127.0.0.1:6883 -o hello-copy.txt examples/hello.manifest.json
go run ./cmd/p2p-share get -peer 127.0.0.1:6883 -o hello-copy2.txt examples/hello.manifest.json

# Or download from a plain web server — no peers at all:
go run ./cmd/p2p-share get -webseed https://cdn.example.com/hello.txt -o hello-copy.txt examples/hello.manifest.json

# Full end-to-end demo (builds, seeds, downloads, verifies):
bash examples/demo.sh
bash examples/demo-selective.sh
bash examples/demo-magnet.sh
bash examples/demo-dht.sh
bash examples/demo-webseed.sh
bash examples/demo-bandwidth.sh
bash examples/demo-pex.sh
bash examples/demo-dht-known.sh
bash examples/demo-blocks.sh
bash examples/demo-partial-resume.sh
bash examples/demo-check.sh
bash examples/demo-sequential.sh
bash examples/demo-signed.sh
bash examples/demo-seed-goals.sh
bash examples/demo-multi-tracker.sh
bash examples/demo-connection-limits.sh
bash examples/demo-blocklist.sh
bash examples/demo-peer-bans.sh
bash examples/demo-json.sh

# Or fetch in order, start of the file first (preview/streaming):
go run ./cmd/p2p-share get -peer 127.0.0.1:6881 -sequential -o hello-copy.txt examples/hello.manifest.json

# Or publish signed, so leechers can pin your key:
go run ./cmd/p2p-share keygen -o publisher.key
go run ./cmd/p2p-share manifest -sign-key publisher.key -o hello.manifest.json examples/hello.txt
go run ./cmd/p2p-share get -trusted-key <publisher-public-key-hex> -peer 127.0.0.1:6881 -o hello-copy.txt hello.manifest.json

# Seed until you have given back twice the content, then stop
# on your own — or keep seeding after a download until ratio 1:
go run ./cmd/p2p-share seed -until-ratio 2 -seed-time 2h examples/hello.manifest.json examples/hello.txt
go run ./cmd/p2p-share get -peer 127.0.0.1:6881 -seed-after -until-ratio 1 -o hello-copy.txt examples/hello.manifest.json

# Bound who can connect to your seeder (defaults: 100 total, 20 per IP):
go run ./cmd/p2p-share seed -max-inbound 10 -max-inbound-per-ip 3 examples/hello.manifest.json examples/hello.txt

# Refuse whole addresses/networks in both directions (!addr = exception):
go run ./cmd/p2p-share seed -blocklist blocked.txt examples/hello.manifest.json examples/hello.txt
go run ./cmd/p2p-share get -blocklist blocked.txt -peer 127.0.0.1:6881 -o hello-copy.txt examples/hello.manifest.json

# Corrupt senders are banned by IP for 1h by default; tune or disable:
go run ./cmd/p2p-share get -ban-corrupt 15m -peer 127.0.0.1:6881 -o hello-copy.txt examples/hello.manifest.json
go run ./cmd/p2p-share seed -ban-corrupt 0 examples/hello.manifest.json examples/hello.txt

# Deep-check the local piece store; -repair removes proven-bad files:
go run ./cmd/p2p-share check examples/hello.manifest.json
go run ./cmd/p2p-share check -repair -json examples/hello.manifest.json

# Machine-readable output for scripts (one JSON document):
go run ./cmd/p2p-share show -json examples/hello.manifest.json
go run ./cmd/p2p-share verify -json examples/hello.manifest.json examples/hello.txt
```
