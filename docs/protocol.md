# p2p-share wire protocol

Peers exchange file pieces over a single stream connection (TCP in
normal use). The layout mirrors the classic BitTorrent peer protocol
where that helps familiarity, with one simplification: the swarm is
identified by the **manifest root hash** instead of an info-hash.
Pieces are requested **whole** by default, or in sub-piece blocks
with peers that advertise the block capability (see
[block-requests.md](block-requests.md)).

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
| 8 | reserved (feature bits; byte 0 bit 0 = block requests) |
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
with pieces larger than the cap is served through block requests
instead of whole.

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
| 9 | metadata-request | — (extension: send the manifest) |
| 10 | metadata | manifest JSON (extension, see [magnet.md](magnet.md)) |
| 11 | peer-exchange | length-prefixed `host:port` strings (extension, see [peer-exchange.md](peer-exchange.md)) |
| 12 | block-request | index, begin, length (extension, see [block-requests.md](block-requests.md)) |
| 13 | block | index, begin, data (extension) |
| 14 | block-cancel | index, begin, length (extension) |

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
- `cancel` withdraws a request — a whole-piece cancel also withdraws
  block requests for that piece; the piece may still arrive if it was
  already in flight, and is then handled like any other piece.
- Block messages (types 12–14) are only sent to peers that advertised
  the capability in the handshake reserved bytes; a peer that did not
  is only ever sent whole-piece requests. See
  [block-requests.md](block-requests.md) for assembly, scheduling and
  corruption rules.
- `metadata-request` (type 9, a p2p-share extension) asks for the
  swarm's manifest so a magnet-link leecher can bootstrap; the
  `metadata` answer (type 10) is the manifest JSON. It is served
  regardless of choke state but at most 4 times per connection,
  and the requester accepts it only if it validates and hashes to
  the root pinned in the handshake — see [magnet.md](magnet.md).
  An unsolicited `metadata` message is a protocol violation.

## Transfer behaviour

The engine (`internal/swarm`) drives connections as follows:

- On connect, each side sends its bitfield. Upload slots are
  allocated **tit-for-tat**: every 10 seconds the interested peers
  are ranked by recent throughput (20-second window) and only the
  top 4 stay unchoked, plus one extra choked peer unchoked
  optimistically for 30 seconds at a time so newcomers can prove
  themselves. While downloading, ranking favours peers that upload
  to us fastest; a seeder favours the fastest downloaders.
  Announcing `interested` or a peer disconnecting re-ranks
  immediately, so in a swarm of five or fewer nobody waits for the
  tick. Requests from a choked peer are ignored.
- A downloader requests **rarest-first**: among the pieces it misses,
  it asks for the one fewest connected peers claim (ties broken at
  random), so scarce pieces spread before their holders disappear.
  At most 4 requests per peer are outstanding, and a piece is
  requested from only one peer at a time.
- Every stored piece is announced to all other connected peers with
  `have`, and a downloader serves requests for pieces it already
  holds — leechers upload too.
- A `piece` that fails hash verification is never stored and its
  sender is disconnected; its in-flight pieces return to the pool.
  The same happens to a peer that disconnects or stays silent for
  two minutes, and a `choke` frees that peer's pending requests
  immediately.
- Requesting a piece the receiver does not hold (stale bitfield) is
  ignored rather than punished; the requester's silence timeout
  eventually frees it to ask elsewhere.
