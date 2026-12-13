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
- [ ] Seeder and leecher over TCP with rarest-first piece selection
- [ ] CLI: `manifest`/`show`/`verify` done; `seed` and `get` next
- [ ] End-to-end demo: two peers on localhost exchanging a file
- [ ] Self-review checklist + public flip

## Design notes

- A manifest is the only thing a leecher must obtain out of band; piece
  hashes inside it make every transfer self-verifying, so a corrupt or
  malicious piece is detected and discarded, never written to the output.
- Piece size defaults to 256 KiB; the last piece may be short.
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
```
