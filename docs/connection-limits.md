# Inbound connection limits

A seeder's listener is the one part of p2p-share any stranger can
reach, so it is the one part that must not accept work without
bound. Every accepted socket costs a goroutine and — until the
10-second handshake timeout fires — a slot a client can hold just
by connecting and saying nothing. Without a cap, a few hundred
silent sockets crowd out every honest leecher: a connection flood
needs no bandwidth and no valid protocol traffic.

## The caps

Two caps guard simultaneous **inbound** connections:

| Cap | Default | Flag |
| --- | --- | --- |
| Total inbound connections | 100 | `-max-inbound` |
| Inbound connections from one IP | 20 | `-max-inbound-per-ip` |

Both flags exist on `seed` and on `get` (where they guard the
`-listen` socket while downloading and keep guarding it through
`-seed-after`). A flag value of `0` means "the default", a
positive value sets the cap, and `-1` disables that cap for
operators who would rather accept the flood risk than refuse a
peer. Anything below `-1` is rejected before any file or network
work, so a typo cannot quietly become some other limit.

```sh
# A small home seeder: at most 10 leechers at once, 3 per address.
p2p-share seed -max-inbound 10 -max-inbound-per-ip 3 album.manifest.json ./album

# A well-provisioned mirror: raise the total, drop the per-IP cap.
p2p-share seed -max-inbound 500 -max-inbound-per-ip -1 album.manifest.json ./album
```

When either flag is set, the run says so up front
(`inbound connection limits: 10 total, 3 per IP`), and the final
summary reports how many connections the caps turned away, when
that number is not zero.

## How enforcement works

- The slot is reserved **before the handshake**, at accept time.
  A silent or slow-handshaking client occupies a slot exactly like
  an established peer — bounding only handshaken peers would leave
  the flood wide open.
- A connection over either cap is closed immediately, unhandshaken.
  It is not queued: a queue would just move the unbounded waiting
  somewhere else, and an honest leecher refused today can retry —
  trackers, the DHT and peer exchange all re-discover seeders.
- The slot is released when the connection ends, however it ends
  (clean disconnect, protocol violation, handshake timeout,
  shutdown), and the next arrival takes it.
- The per-IP budget keys on the IP alone, normalised so the same
  host arriving as IPv4 and as IPv4-in-IPv6 (dual-stack sockets)
  shares one budget instead of getting two.
- Caps can be reconfigured while serving
  (`Node.ConfigureConnectionLimits`): live connections are never
  dropped; lowering a cap only refuses new arrivals until
  departures bring the count back under it.

## What is not capped

Outbound connections are never counted. Peers we dial ourselves —
`seed -peer`, and everything `get` dials — were chosen by us or by
discovery we opted into, and `get` already bounds how many it
dials (`-max-peers`, default 50). Capping inbound therefore cannot
starve a download that is making progress through its own dials.

## Choosing values

- The per-IP default (20) is deliberately not tiny: households,
  campuses, offices and carrier-grade NAT put many honest peers
  behind one address, and a cap of 2–3 would refuse most of them.
  Lower it only when you know your leechers are not NAT-shared.
- The total default (100) is generous for a popular seeder while
  keeping a flood a nuisance instead of an outage. Each live
  connection is a goroutine plus message buffers, so the real
  ceiling on a small machine is memory and upload bandwidth —
  pair a raised total with `-max-upload` so the slots you admit
  share a bounded pipe.
- Refusals are counted, not hidden: if the summary keeps reporting
  refused connections on a seeder you run for friends, the caps —
  not the swarm — are the bottleneck, and raising them is the fix.
