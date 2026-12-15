# Bandwidth limits

`seed` and `get` accept `-max-upload` and `-max-download` caps so a
swarm participant can share a connection politely instead of
saturating it:

```sh
p2p-share seed -max-upload 500KB album.manifest.json ./album
p2p-share get -peer 127.0.0.1:6881 -max-download 2MiB album.manifest.json
```

## Values

Plain numbers are bytes per second. `KB`/`MB`/`GB` are decimal
(1000-based, as ISPs quote them); `KiB`/`MiB`/`GiB` are binary
(1024-based). Fractions (`1.5MiB`) and a trailing `/s` are accepted.
`0` — or omitting the flag — means unlimited. Anything unparseable
is an error at startup, never a silent fallback to unlimited: a
mistyped cap that quietly did nothing would be worse than no cap.

## How pacing works

Each direction is a token bucket (`internal/swarm/ratelimit.go`).
The bucket starts full with a burst allowance of one piece or one
second of rate, whichever is larger, so a fresh node starts at full
speed and a single piece is never split or delayed by a burst
smaller than itself. After the burst, transfers pace out at the
sustained rate. Reservations may drive the bucket into debt — a
piece larger than the burst waits for its deficit — and concurrent
waiters are served in reservation order, so the cap is a cap on the
node as a whole, not per peer: four peers share one upload budget,
they do not each get one.

Where the wait happens depends on the direction:

- **Upload** waits *before* the piece (or manifest, for a magnet
  metadata request) is sent, so the cap bounds bytes put on the
  wire.
- **Web-seed download** waits *before* the range fetch, for the
  same reason: that traffic is ours to schedule.
- **Peer download** can only wait after a piece arrives — the bytes
  already crossed the wire — so the wait paces storing, announcing,
  and refilling the request pipeline, which is what stops the next
  pieces being asked for. A duplicate copy that lost the endgame
  race skips the wait: it changes nothing and must not delay
  completion. A corrupt piece is rejected before pacing, so bad
  bytes never consume download budget.

Cancelling (Ctrl-C) refunds a pending reservation, so an aborted
transfer leaves no debt behind.

## Reporting

A capped run says so up front (`bandwidth caps: upload …/s,
download …/s`), and `get` ends with how many transfers the caps
paced and the total waiting. `Node.Stats()` exposes the configured
limits plus `ThrottleWaits`/`ThrottleWait` for embedders.

## Honest limits

- Pacing is per piece, not per byte on the wire: within one piece
  the transfer runs at line rate. With the default 256 KiB pieces
  and a very low cap, traffic is bursty at piece granularity — the
  *average* respects the cap, the instant rate does not.
- The peer-download cap cannot un-send bytes a fast seeder already
  pushed into the pipeline (up to 4 pieces per peer in flight); it
  bounds the sustained rate, not the first burst.
- Control messages (have, choke, keep-alive, requests) are not
  paced; they are tiny next to piece data and pacing them would
  stall the protocol's own feedback loops.
