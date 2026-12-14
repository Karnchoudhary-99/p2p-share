# Magnet links and metadata exchange

A manifest file is one more thing to send someone before they can
download. A magnet link replaces it: one URI naming the swarm by its
manifest root hash, with optional hints for finding peers. The
leecher fetches the manifest itself from a peer and verifies it
against the root hash in the link, so the link is the only thing
that has to arrive over a trusted channel.

```sh
p2p-share magnet -tracker http://127.0.0.1:6969 -peer 127.0.0.1:6881 hello.manifest.json
# magnet:?dn=hello.txt&tr=http%3A%2F%2F127.0.0.1%3A6969&x.pe=127.0.0.1%3A6881&xt=urn%3Ap2p-share%3A<root-hash>

p2p-share get -o hello-copy.txt 'magnet:?xt=urn:p2p-share:<root-hash>&x.pe=127.0.0.1:6881'
```

`manifest` and `show` also print the bare link (no hints).

## Link format

The layout follows the BitTorrent magnet convention:

| Parameter | Meaning |
| --- | --- |
| `xt=urn:p2p-share:<root-hash>` | required, exactly one; 64 hex chars |
| `dn=<name>` | optional display name — a hint, never trusted as a path |
| `tr=<tracker-url>` | optional, repeatable; http(s), no credentials |
| `x.pe=<host:port>` | optional, repeatable; direct peer hint |
| `ws=<web-seed-url>` | optional, repeatable; http(s) piece source (see [web-seed.md](web-seed.md)) |

Unknown parameters are ignored (other tools may add their own), but
everything acted on is validated strictly and bounded (at most 16
trackers, 64 peers, 16 web seeds, 256-byte name): a pasted link is untrusted
input. Duplicate hints are deduplicated. Explicit `-peer`/`-tracker`/`-webseed`
flags merge with the link's hints, flags first.

## How `get` resolves a link

1. **Cache first.** A manifest cached in the piece store
   (`.p2p-share/<root>/manifest.json`, or `-dir`) by an earlier
   `get` is reused if its root hash matches — resuming, or
   re-assembling a complete download, needs no network.
2. **Find a peer.** Link/flag peers are used directly; with only
   tracker hints, trackers are queried in order until one answers,
   and the discovered peers serve both the manifest fetch and the
   download.
3. **Fetch and verify.** Peers are asked in order (wire messages 9
   and 10, see [protocol.md](protocol.md)). A manifest is accepted
   only if it decodes, fully validates (piece table, file table),
   and hashes to exactly the root in the link. A peer that is
   unreachable, in another swarm, or answers with a different
   manifest is skipped — substitution is impossible without
   breaking SHA-256.
4. **Download as usual**, including `-only` selective download: the
   selection is resolved against the fetched manifest before any
   piece is requested. The fetched manifest is cached in the store.

Serving is bounded: a node answers at most 4 metadata requests per
connection (one is the honest case), regardless of choke state —
a magnet leecher cannot earn an upload slot before it knows the
piece table — and the manifest bytes count toward upload stats.

## Limits

- The manifest travels as one wire message, so it shares the
  16 MiB payload cap: roughly 100k+ pieces. Larger swarms need
  block-level metadata transfer, which does not exist yet; such a
  manifest still works as a file.
- A bare link with no hints and no cache cannot bootstrap — there
  is no DHT yet. Embed a tracker or peer hint, or pass
  `-peer`/`-tracker`.
- Older peers do not know message types 9/10 and will disconnect a
  metadata requester as a protocol violation; the fetch then falls
  through to the next peer.
