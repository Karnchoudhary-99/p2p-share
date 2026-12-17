# Peer bans

Piece hashes already decide what content is accepted, so a corrupt
peer cannot poison a download — it can only waste bandwidth. The
question is what happens next. Dropping the connection is the
minimum, but on its own it is not much of a defence: the same
address can reconnect, or be handed back by a tracker, the DHT or
peer exchange, and waste the same bandwidth again. So a peer
**caught** sending corrupt data is banned for a while: refused
before the handshake in both directions, exactly like a
[blocklisted](blocklist.md) address, until the ban expires.

## Only proof bans

A ban requires proof, not suspicion:

- A whole piece whose bytes do not hash to the manifest — whether
  it was requested, pushed unsolicited, or arrived as a duplicate
  copy that lost the endgame race.
- A block assembly that fails its hash when **one** peer
  contributed every block. With several contributors the bad block
  cannot be attributed, and with resumed blocks it may have come
  from disk, so nobody is punished and the piece is simply
  re-fetched.

An honest node re-verifies pieces before serving them and TCP does
not silently rewrite payloads, so a hash mismatch means the sender
does not hold what it claims. Timeouts, disconnects, chokes,
protocol errors and out-of-range piece indices never ban — a slow
or buggy peer is dropped, not punished. A store failure on our own
side after a piece verified never bans the sender either.

## How a ban works

- The ban keys on the **IP address**, not the peer ID (random per
  restart) and not the port (likewise). IPv4-mapped IPv6 forms and
  zone suffixes are normalised, so one peer cannot split into two
  bans by changing socket flavour.
- **Inbound**, a banned address is refused at accept time, before
  the [connection-limit](connection-limits.md) slot reservation and
  the handshake. **Outbound**, a banned IP literal is never
  dialled, and a hostname that resolves to a banned address is
  closed before the handshake — however the address was learned:
  explicit `-peer`, tracker, DHT and peer exchange are all judged
  the same.
- The caught peer's other live connections (same IP, same peer ID)
  are closed. Other peers behind the same address keep their live
  connections; only new connections are refused.
- A banned address leaves the peer-exchange registry and is neither
  learned nor gossiped, so re-gossip cannot launder it back in. A
  ban is local evidence, though — it is never broadcast as a verdict
  on the peer for other nodes.
- Bans expire. The registry is bounded (4,096 addresses; expired
  bans go first, then the one closest to expiring) and lives in
  memory only: a restart starts with a clean slate, which is also
  an honest peer's way back in early.

## The cost: shared addresses

An IP ban cannot tell apart the corrupt sender from honest peers
behind the same NAT address. Their live connections survive, but
new connections from that address are refused until expiry. That
collateral is why the duration is bounded and configurable rather
than permanent, and why the operator's blocklist — with its allow
exceptions — remains the tool for addresses that should never be
talked to at all. IPv6 privacy addresses rotate inside a prefix,
so an exact-IP ban is weaker there; blocking the prefix is again
the blocklist's job, not a guess this code makes on its own.

## Controls

```sh
p2p-share get -peer 203.0.113.7:6881 album.manifest.json   # default: 1h ban
p2p-share get -ban-corrupt 15m album.manifest.json         # shorter ban
p2p-share seed -ban-corrupt 0 album.manifest.json ./album  # drop only, never ban
```

`-ban-corrupt` on `seed` and `get` sets the duration (default
`1h`); `0` disables banning, and a negative value fails at
startup. A non-default choice is named in the banner. When bans
happen, the summary says so:

```
peer bans: 1 corrupt sender(s) banned, 2 inbound and 1 outbound connection(s) refused
```

A seeder told to `-peer` a banned address stops retrying it and
says so once, instead of logging a refusal every few seconds
until the ban expires.
