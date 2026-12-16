# IP blocklist

Discovery is untrusted by design: a tracker, the DHT or peer
exchange can hand this node any address, and any stranger can dial
its listener. Piece hashes decide what content is accepted, so a
hostile peer cannot corrupt a download — but an operator may still
have addresses they never want to talk to at all: a known-abusive
range, a network their policy excludes, a peer that floods every
swarm it joins. The blocklist is that list, enforced before the
handshake in both directions, so a blocked peer learns nothing —
not even that this node serves the swarm it asked about.

## The file

`-blocklist <file>` on `seed` and on `get`, one entry per line:

```
# a comment
203.0.113.7                  # a single IPv4 address
198.51.100.0/24              # an IPv4 network
2001:db8::/32                # an IPv6 network
192.0.2.10 - 192.0.2.20      # an inclusive address range
!198.51.100.9                # an allow exception inside a block
```

- Blank lines and comments (whole-line, or trailing after a space)
  are ignored. Duplicate entries collapse.
- An **allow exception always wins** over a block, whatever order
  the lines appear in, so a broad network can be blocked while one
  known-good host inside it stays reachable.
- A prefix with host bits set (`198.51.100.9/24`) is read as its
  network (`198.51.100.0/24`).
- IPv4-in-IPv6 forms match their IPv4 entries, so a peer arriving
  over a dual-stack socket cannot slip past an IPv4 rule.
- Anything the parser cannot understand is an error naming the
  line, and a missing or malformed file fails `seed`/`get` at
  startup — before any import, listen or dial. A blocklist with a
  typo must never silently block less (or more) than was written.
  The file is capped at 8 MiB / 100,000 entries, so pointing the
  flag at the wrong file fails clearly instead of eating memory.

```sh
p2p-share seed -blocklist blocked.txt album.manifest.json ./album
p2p-share get -blocklist blocked.txt -tracker http://tracker.example:6969 'magnet:?xt=urn:p2p-share:…'
```

When a list is loaded the run says so up front
(`blocklist: 3 blocked entries, 1 allow exception(s) from blocked.txt`),
and the final summary reports refusals when any happened
(`blocklist refused 2 inbound and 1 outbound connection(s)`) —
including on a `get` that failed because every peer it knew was
blocklisted.

## How enforcement works

- **Inbound:** the remote address is checked at accept time,
  before the [connection-limit](connection-limits.md) slot
  reservation, so blocked arrivals cannot crowd honest peers out
  of the caps either. The socket is closed unhandshaken.
- **Outbound:** a blocked IP literal is never dialled. A hostname
  cannot be judged until it resolves, so the connection's remote
  address is re-checked after dialling and closed before the
  handshake if it landed in a blocked network. This applies to
  every dial, however the address was learned — `-peer`, tracker,
  DHT and peer exchange are all judged the same.
- **Magnet bootstrap:** fetching the manifest honours the list the
  same way, so a blocked hint is skipped (and named in the error
  if every hint was blocked) rather than asked.
- **Seed outbound joins:** `seed -peer <blocked>` says so once and
  does not retry — retrying cannot change the operator's own list.
- The list can be replaced while serving
  (`Node.ConfigureBlocklist`): live connections are never dropped;
  only new arrivals and dials are judged against the new list.

## What it is not

- It is not authentication: addresses can be spoofed on some
  networks, NATs put many people behind one address, and a blocked
  peer can return from a new address. Content safety never depends
  on it — piece hashes do that — the list only controls who this
  node spends connections on.
- It does not stop others gossiping a blocked address to this
  node, and it does not hide this node's own address from trackers
  or the DHT. It refuses connections, in both directions, and
  counts them.
- Web seeds are operator-chosen URLs, not peer addresses, and are
  not blocklist-checked; do not pass a `-webseed` you do not want
  fetched.
