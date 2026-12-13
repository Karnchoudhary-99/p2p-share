# p2p-share

BitTorrent-like peer-to-peer file sharing in Go — project #44 of the
portfolio program. Files are split into fixed-size pieces, every piece is
SHA-256 verified against a manifest, and peers exchange pieces they are
missing until each peer can reassemble and verify the whole file.

> **Status:** in progress (started 2026-12-13). Standard library only.

## Roadmap

- [x] Project scaffold (Go module, README roadmap, license, gitignore, CI)
- [ ] Piece manifest: chunking, per-piece SHA-256, root hash, JSON save/load
- [ ] Piece store: verified put/get, bitfield of held pieces
- [ ] Peer wire protocol: handshake, bitfield, request/piece messages
- [ ] Seeder and leecher over TCP with rarest-first piece selection
- [ ] CLI: `manifest`, `seed`, `get` subcommands
- [ ] End-to-end demo: two peers on localhost exchanging a file
- [ ] Self-review checklist + public flip

## Design notes

- A manifest is the only thing a leecher must obtain out of band; piece
  hashes inside it make every transfer self-verifying, so a corrupt or
  malicious piece is detected and discarded, never written to the output.
- Piece size defaults to 256 KiB; the last piece may be short.
