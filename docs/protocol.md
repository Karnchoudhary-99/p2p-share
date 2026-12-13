# p2p-share wire protocol

Peers exchange file pieces over a single stream connection (TCP in
normal use). The layout mirrors the classic BitTorrent peer protocol
where that helps familiarity, with two simplifications: pieces are
requested and sent **whole** (no sub-piece blocks), and the swarm is
identified by the **manifest root hash** instead of an info-hash.

All integers are big-endian. A peer that violates the layouts below —
wrong lengths, unknown types, out-of-range indexes, spare bitfield
bits — is disconnected; its claims are never half-applied.

## Handshake

Both sides send the handshake immediately on connect, then validate
the other's before any message is read:

| Bytes | Field |
| --- | --- |
| 1 | length of the protocol name (11) |
| 11 | protocol name, `p2p-share/1` |
| 8 | reserved (zero; future feature bits) |
| 32 | manifest root hash (SHA-256) |
| 20 | peer ID (`-PS0001-` + 12 random bytes) |

The connection is dropped if the name/version differs, the root hash
is for a different swarm, the peer ID is all zero, or the peer ID
equals our own (we dialled ourselves). The peer ID is not an identity
or a credential — it only distinguishes connections.

## Messages

After the handshake, every message is framed as:

| Bytes | Field |
| --- | --- |
| 4 | length: type byte + payload |
| 1 | message type |
| length − 1 | payload |

A length of **zero** is a keep-alive (no type byte); receivers skip
it. Payloads are capped at 16 MiB, checked from the length prefix
before allocating, so a hostile prefix cannot force a huge allocation.
The cap is far above the default 256 KiB piece size; a manifest built
with larger pieces cannot be served until block-level requests exist.

| Type | Name | Payload |
| --- | --- | --- |
| 0 | choke | — |
| 1 | unchoke | — |
| 2 | interested | — |
| 3 | not-interested | — |
| 4 | have | 4-byte piece index |
| 5 | bitfield | packed held-piece bits, MSB-first |
| 6 | request | 4-byte piece index |
| 7 | piece | 4-byte piece index + piece data |
| 8 | cancel | 4-byte piece index |

## Session rules

- Connections start **choked** and **not interested** in both
  directions. Requests are only served after an unchoke.
- A peer may send **one bitfield**, ideally first. Its length must be
  exactly `ceil(pieces / 8)` and the spare bits past the last piece
  must be zero. `have` messages then announce newly acquired pieces;
  a `have` received before the bitfield is kept, never un-claimed.
- Duplicate `have`/choke/interest messages are legal and change
  nothing.
- A `piece` message is only a claim: the receiver verifies the data
  against the manifest hash before storing it, so a corrupt or
  malicious piece is discarded, never written to the output file.
- `cancel` withdraws a request; the piece may still arrive if it was
  already in flight, and is then handled like any other piece.
