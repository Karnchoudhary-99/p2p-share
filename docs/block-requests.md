# Block requests

Pieces are the unit of verification, but they no longer have to be
the unit of transfer. A leecher that is talking to a block-capable
peer fetches each claimed piece in fixed-size **blocks** (16 KiB by
default, `-block-size` to change, 1–128 KiB) and assembles the piece
locally before hash-checking and storing it, exactly as a whole
piece is checked. Implemented in `internal/peer/block.go` (wire),
`internal/swarm/blocks.go` (assembly and scheduling) and
`internal/store/range.go` (serving ranges).

## Why

- **Progress inside a piece survives a peer leaving.** With
  whole-piece requests, a peer that disconnects, chokes or times out
  mid-piece wastes everything it sent. A partial assembly belongs to
  the download, not to the connection: the next peer is asked only
  for the blocks still missing.
- **Pieces larger than the wire payload cap become servable.** One
  message is capped at 16 MiB, so a manifest built with larger pieces
  could not be served whole at all. Blocks have no such ceiling.
- **Finer pacing and accounting.** Bandwidth caps pace per block
  instead of per piece, and `Stats` counts blocks received/served.

## Negotiation

Blocks are an extension, negotiated in the handshake: reserved byte
0, bit 0 advertises block capability. A peer that did not advertise
it is only ever sent whole-piece `request`/`cancel` messages — it
would reject block message types as unknown — and a block-capable
peer still answers whole-piece requests, so old and new clients
share a swarm. `-no-blocks` (or `DownloadOptions.NoBlocks`) forces
whole-piece fetching even with capable peers; an oversize piece then
simply cannot be fetched from peers (a web seed still can).

| Type | Name | Payload |
| --- | --- | --- |
| 12 | block-request | index, begin, length (4 bytes each) |
| 13 | block | index, begin, data |
| 14 | block-cancel | index, begin, length |

A whole-piece `cancel` also withdraws any block requests for that
piece. Block length is bounded at 128 KiB on the wire, whatever the
requester is configured with, so no single request can make a peer
put more than that on the wire.

## Scheduling

Piece scheduling is unchanged — rarest-first, at most 4 pieces
claimed per peer, endgame duplication, request timeouts (see
[download.md](download.md)). Blocks ride inside a claim:

- At most **32 block requests are outstanding per peer**, topped up
  as blocks arrive, so a huge piece never queues thousands of
  requests ahead of a cancel on the connection.
- A block arrival refreshes the piece request's clock: a peer that
  is delivering blocks is making progress, and a large piece
  legitimately takes longer than one request timeout. A peer whose
  request was abandoned for slowness is not fed fresh blocks, but
  blocks it does send are still folded in.
- Duplicate blocks (endgame losers, re-sends) are ignored and spend
  no download budget. Blocks nobody asked that peer for are ignored
  too, which bounds assembly memory to pieces actually claimed.
- An **off-grid block** — unaligned begin, wrong length for its
  offset, past the end of the piece — is a protocol violation and
  drops the sender: an honest peer sends exactly what was requested.

## Corruption

A block cannot be hash-checked alone; the assembled piece is. If it
fails and **one peer sent every block**, that peer is provably
corrupt and is dropped, like a corrupt whole piece. If several
peers contributed, the bad block cannot be attributed, so the
assembly is discarded and the piece re-fetched without punishing
anyone.

On the serving side, ranges are read through the store's
verified-range path: a piece is hash-verified (streamed, so memory
stays bounded) before its first range is served from a given
on-disk state, and re-verified if the piece file changes. A corrupt
piece is never served, in whole or in part. Requests from choked
peers, for unheld pieces, or for ranges outside the piece are
ignored, as whole-piece requests are.

## Observability

`get` reports blocks when any moved:

```text
blocks: 19 received, 0 served
```

`examples/demo-blocks.sh` seeds a file with 256 KiB pieces and
downloads it in 16 KiB blocks, asserting the block count and a
byte-identical copy.
