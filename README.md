# p2p-share

BitTorrent-like peer-to-peer file sharing in Go — project #44 of the
portfolio program. Files are split into fixed-size pieces, every piece is
SHA-256 verified against a manifest, and peers exchange pieces they are
missing until each peer can reassemble and verify the whole file.

> **Status:** in progress (started 2026-12-13). Standard library only.

## Roadmap

- [x] Project scaffold (Go module, README roadmap, license, gitignore, CI)
- [x] Piece manifest: chunking, per-piece SHA-256, root hash, JSON save/load
- [x] Piece store: verified put/get, bitfield of held pieces
- [x] Peer wire protocol: handshake, bitfield, request/piece messages
      (spec: [docs/protocol.md](docs/protocol.md))
- [x] Seeder and leecher over TCP with rarest-first piece selection
- [x] CLI: `manifest`/`show`/`verify`/`seed`/`get`
- [x] Tit-for-tat choking (top-4 by throughput + optimistic unchoke),
      per-peer transfer stats
- [ ] End-to-end demo script + peer discovery (tracker or DHT)
- [ ] Request timeouts per piece, endgame mode
- [ ] Self-review checklist + public flip

## Design notes

- A manifest is the only thing a leecher must obtain out of band; piece
  hashes inside it make every transfer self-verifying, so a corrupt or
  malicious piece is detected and discarded, never written to the output.
- Piece size defaults to 256 KiB; the last piece may be short.
- Downloads are rarest-first across all connected peers (at most 4
  requests in flight per peer, a piece requested from one peer at a
  time), stored pieces are announced with `have`, and leechers serve
  what they hold. A peer that sends a corrupt piece, disconnects, or
  goes silent is dropped and its in-flight pieces are re-requested
  from the remaining peers. Pieces persist in `.p2p-share/<root>/`,
  so an interrupted `get` resumes.
- Upload slots are tit-for-tat: interested peers are re-ranked every
  10 s by recent throughput and only the top 4 (plus one rotating
  optimistic peer) stay unchoked — seeders favour fast downloaders,
  leechers favour peers that upload to them. `get` and `seed` report
  transferred bytes when they finish.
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
```
