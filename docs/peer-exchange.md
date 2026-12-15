# Peer exchange (PEX)

Peer exchange lets connected peers gossip the listen addresses of
other swarm members, so one starting peer is enough to find the
rest of the swarm — no tracker, no DHT lookup. It is the third
discovery route, alongside the [tracker](tracker.md) and the
[DHT](dht.md), and the only one that needs no infrastructure at
all: discovery rides on connections that already exist.

## How it works

- Every node remembers peer listen addresses: ones it dialled
  successfully, and ones peers gossiped to it. The registry is
  bounded (256 addresses, least-recently-seen evicted).
- On connect, each side sends its bitfield, then a
  **peer-exchange message** (wire type 11): its own advertised
  listen address first, then the freshest known peers, at most
  50 addresses.
- Newly learned addresses are re-gossiped to the node's other
  connections, so knowledge propagates hop by hop. Only *new*
  addresses are re-gossiped, so propagation stops as soon as
  everyone knows — gossip cannot loop.
- A downloading node **dials** newly learned addresses, once each,
  up to a total cap (`-max-peers`, default 50). A failed address
  is never retried within one download, however often it is
  gossiped. Addresses remembered from earlier connections are
  dialled at download start too, under the same cap.
- A serving node does not dial gossiped addresses; it remembers
  them and introduces newcomers to the rest of the swarm.

Two seeders find each other with an outbound connection:

```sh
p2p-share seed -addr 127.0.0.1:6881 album.manifest.json ./album
p2p-share seed -addr 127.0.0.1:6882 -peer 127.0.0.1:6881 album.manifest.json ./album
# A leecher that only knows the second seeder still finds both:
p2p-share get -peer 127.0.0.1:6882 -o ./album-copy album.manifest.json
```

A leecher that listens while downloading is a full swarm member —
others can dial it, fetch pieces it already holds, and learn the
rest of the swarm from it:

```sh
p2p-share get -peer 127.0.0.1:6881 -listen 127.0.0.1:6883 -o ./album-copy album.manifest.json
# Someone else needs only this leecher's address:
p2p-share get -peer 127.0.0.1:6883 -o ./album-copy2 album.manifest.json
```

`seed` always advertises its announce address (the `-announce`
value, or the listen address with a wildcard mapped to loopback).
`get` advertises only with `-listen` (plus optional `-announce`
for NAT/hostnames); without it, a leecher still learns and dials
gossiped peers, it just cannot be dialled back.

## Wire shape

Type 11, payload a sequence of length-prefixed UTF-8 `host:port`
strings:

```
[1-byte length][address] [1-byte length][address] ...
```

At most 50 addresses per message. Addresses are normalised
(lowercase hostname, canonical IP, decimal port) so the same peer
in different spellings de-duplicates. Unspecified addresses
(`0.0.0.0`, `::`), port 0, service names, zones, duplicates and
trailing garbage are rejected whole — a malformed gossip message
disconnects its sender, like any protocol violation. One
connection may send at most 16 peer-exchange messages; past that
it is flooding, not gossiping.

## Trust and privacy

Gossiped addresses are **untrusted hints**, exactly like tracker
results. The worst a bad hint can do is waste one dial: the
handshake pins the swarm root hash, and every piece is
hash-verified before it is stored. The bounds — 50 per message,
16 messages per connection, 256 remembered, `-max-peers` dialled
per download, each address dialled at most once — keep a hostile
peer from turning gossip into unbounded dialling or state.

The privacy cost is real, though: peer exchange reveals your
listen address to the swarm and passes it on. That is how public
swarms work, but if you only want to talk to peers you chose,
turn it off:

```sh
p2p-share seed -no-pex album.manifest.json ./album
p2p-share get -no-pex -peer 127.0.0.1:6881 -o ./album-copy album.manifest.json
```

With `-no-pex` a node sends no gossip, learns nothing from gossip
received, and dials only explicit/tracker/DHT peers.

`get` and `seed` report peer exchange when it did something:
`peer exchange: learned N peer(s), dialed M, K known`.
