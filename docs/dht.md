# Trackerless discovery (DHT)

The HTTP tracker ([tracker.md](tracker.md)) is a single point of
coordination: convenient, but somebody has to run it. The DHT
removes that somebody. It is a small Kademlia-style distributed
hash table over UDP: seeders announce themselves to the nodes
closest to their manifest's root hash, and leechers ask those
same nodes who is serving the swarm. Any node can bootstrap any
other; there is no privileged server.

```sh
# One well-known node to join through (any participant can be one):
p2p-share dht -addr 127.0.0.1:6882

# Seeder announces through it; leecher discovers through it.
# Neither needs -peer or -tracker.
p2p-share seed -dht 127.0.0.1:6882 hello.manifest.json hello.txt
p2p-share get  -dht 127.0.0.1:6882 -o hello-copy.txt hello.manifest.json

# A bare magnet link works too: peers, then the manifest itself,
# are found through the DHT.
p2p-share get -dht 127.0.0.1:6882 -o hello-copy.txt 'magnet:?xt=urn:p2p-share:<root>'

# Save the nodes a run met, and rejoin through them next time —
# after the first run no bootstrap address is needed at all:
p2p-share get -dht 127.0.0.1:6882 -dht-known known.json -o hello-copy.txt hello.manifest.json
p2p-share get -dht-known known.json -o hello-copy.txt hello.manifest.json
p2p-share seed -dht-known known.json hello.manifest.json hello.txt

# A standalone node can also join an existing DHT, persist its
# table, and refresh it periodically:
p2p-share dht -addr 127.0.0.1:6882 -bootstrap 127.0.0.1:6883 -known known.json -refresh 15m
```

`examples/demo-dht.sh` runs the whole flow end to end, and
`examples/demo-dht-known.sh` shows a restart rejoining with no
bootstrap address at all (below).

## Design

- **One ID space.** Node IDs are random 256-bit values, the same
  space as manifest root hashes (SHA-256). "The nodes closest to
  a root hash" is therefore a well-defined place to store that
  swarm's peer list, and distance is XOR distance, as in
  Kademlia. A node's own ID is per-process: a restarted node
  rejoins as a new node and re-announces — but the contacts it
  knew can be saved and reused (known nodes, below).
- **Routing table.** 256 k-buckets (k = 8), one per possible
  first-differing-bit position relative to the node's own ID,
  most-recently-seen last. A full bucket drops newcomers rather
  than evicting long-lived contacts — nodes that have stayed
  reachable tend to stay reachable. Every valid datagram teaches
  the receiver a contact, so tables fill without explicit joins;
  a node that stops answering is evicted on the next lookup that
  tries it.
- **Iterative lookup.** To find peers for a root hash, a node
  queries the α = 3 closest known contacts in parallel
  (`get_peers`), folds any closer contacts they return into the
  shortlist, and repeats until the 8 closest known nodes have
  all been asked. Rounds are capped (32) so hostile nodes
  inventing ever-closer contacts cannot keep a lookup running.
- **Announce with a token.** `get_peers` answers carry a token:
  an HMAC, under a per-process secret, of the asker's IP and the
  root hash. `announce_peer` must present it. A node can
  therefore only announce an address it can receive replies at,
  for the swarm it asked about — spoofed-source datagrams cannot
  flood a swarm with third-party addresses. The stored host is
  always the announce datagram's source IP; only the TCP port
  comes from the message.
- **Expiry and caps.** Announced peers expire after 15 minutes
  unless refreshed (`seed -dht` re-announces every 5), so crashed
  seeders disappear on their own. A node stores at most 100 peers
  per root hash and 10,000 root hashes, and one response carries
  at most 8 nodes or 50 peers. Datagrams are capped at 8 KiB and
  validated whole — unknown fields, bad IDs, undialable
  addresses are dropped, never half-applied.
- **Refresh.** Every contact carries a last-seen time. A
  long-lived node periodically pings the contacts it has not
  heard from within 15 minutes (the peer-store TTL), evicts the
  silent, replaces any whose address now answers under a
  different ID, and runs lookups toward random IDs in a few
  buckets holding no fresh contact, so the far corners of the
  table keep filling instead of only the bootstrap
  neighbourhood. Fresh contacts are never pinged, so refresh on
  a busy node is nearly free. The standalone `dht` command
  refreshes every `-refresh` (default 15m, `0` disables); a
  seeder refreshes on its announce tick.
- **Known nodes.** `-known file` (standalone `dht`) and
  `-dht-known file` (`seed`/`get`) persist the routing table to
  a small JSON file and load it back next run, so a restart can
  rejoin through last time's nodes with no bootstrap address
  typed in — a bare magnet link plus the file is enough. Saved
  contacts load as unverified hints (stale by construction):
  they are pinged by refresh/bootstrap before anything trusts
  them, and a file of dead addresses costs a few failed pings.
  The file is written atomically with `0600` permissions and
  read strictly — size-capped, unknown fields, trailing data,
  duplicate IDs/addresses and malformed contacts load nothing;
  a missing file is a first run, a broken one is reported and
  ignored. A standalone node also accepts `-bootstrap addr`
  (repeatable) to join an existing DHT instead of only waiting
  for joiners, and verifies its saved contacts at startup.
- **Untrusted, like the tracker.** The DHT can return wrong or
  hostile addresses; the worst case is a wasted dial. Piece
  hashes in the manifest remain the trust anchor, and a magnet
  leecher accepts a fetched manifest only if it hashes to the
  link's root. Discovery failing never stops a seeder, and a
  `get` with explicit `-peer` addresses falls back to them.

## Wire format

One JSON object per UDP datagram. Queries carry a random 32-bit
transaction ID (`tx`) and the sender's node ID (`id`); the single
`response` echoes the transaction ID.

| type            | fields                          | answer                                   |
| --------------- | ------------------------------- | ---------------------------------------- |
| `ping`          | —                               | empty response (liveness + ID exchange)  |
| `find_node`     | `target` (hex key)              | `nodes`: 8 closest known contacts        |
| `get_peers`     | `root` (hex root hash)          | `peers` if stored, else `nodes`; always `token` |
| `announce_peer` | `root`, `port` (TCP), `token`   | empty, or `error` (bad token, store full) |

JSON is deliberately boring: lookup volume is a handful of
datagrams, and an inspectable format beats a compact one here.
The piece-transfer protocol itself is unchanged
([protocol.md](protocol.md)) — the DHT only answers "who might
have it?".

## Limits, honestly

- No NAT traversal: an announced address is the source IP a node
  was seen from plus its claimed TCP port. Behind NAT that port
  must be forwarded for leechers to dial it (same caveat as the
  tracker's `-announce`).
- Bootstrap is still out of band the first time: a brand-new
  node needs one reachable DHT address to join through (`-dht`,
  repeatable). After that, routing-table exchange — and, with
  `-dht-known`, the saved contact list — does the rest.
- Small swarms are the target. k = 8 and α = 3 keep lookups to a
  few round trips; this is not a replacement for the mainline
  BitTorrent DHT at internet scale.
