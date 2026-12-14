# Web seeds (HTTP piece sources)

A swarm with no seeders online is a dead swarm — unless the content
also sits on a plain web server. A **web seed** is an http(s) URL
hosting the shared content; leechers fetch pieces from it with HTTP
range requests, alongside (or instead of) peers. This is the
BitTorrent web-seed idea (BEP 19), adapted to p2p-share manifests.

```sh
# Any static host works — the file just has to be reachable:
p2p-share get -webseed https://cdn.example.com/hello.txt hello.manifest.json

# Or embed the seed in the magnet link as a ws hint:
p2p-share magnet -peer 127.0.0.1:6881 -webseed https://cdn.example.com/hello.txt hello.manifest.json
p2p-share get 'magnet:?xt=urn:p2p-share:<root>&ws=https%3A%2F%2Fcdn.example.com%2Fhello.txt&x.pe=127.0.0.1%3A6881'
```

`-webseed` is repeatable, and explicit flags merge with a magnet
link's `ws` hints, flags first.

## What the URL must host

The URL names the **logical piece stream**:

- single-file manifest → the file itself;
- multi-file manifest → the concatenation of the files in manifest
  order (the stream the pieces were cut from; `show` lists the
  order). A piece may span two files, so per-file URLs cannot work —
  publish the concatenated stream, e.g. `cat disc1/* disc2/* > stream.bin`.

Selective downloads (`get -only …`) fetch only the ranges the
selection needs.

## How fetching works

- Each request asks for exactly one piece:
  `Range: bytes=<offset>-<offset+length-1>`.
- A `206` reply must carry a `Content-Range` matching the request
  and the manifest's stream size; the body must be exactly the
  piece length.
- A server that ignores `Range` and replies `200` with the whole
  stream (e.g. `python -m http.server`) is tolerated: the prefix
  before the piece is discarded (bounded by the piece offset) and
  the piece is read from the stream. A declared `Content-Length`
  that disagrees with the manifest fails fast — that URL hosts
  something else.
- Redirects are followed (CDN style), at most 5, never to a
  non-http(s) scheme or a URL with credentials.
- Every piece is SHA-256-verified against the manifest before it
  is stored. A web seed is exactly as untrusted as a peer: wrong,
  stale or hostile content is detected and discarded, never
  written to the output.

## Scheduling with peers

Web-seed workers (4 concurrent fetches by default) run inside the
same download as the peers:

- Workers claim rarest-first pieces that **no peer is already
  fetching**, and peer requests likewise skip web-claimed pieces
  outside endgame — the sources complement instead of duplicating.
- A piece that fails on one seed is tried on the next; a piece
  every seed fails is left to the peers rather than retried
  forever. One broken seed never fails a download another source
  can finish.
- A download may run on web seeds alone (no `-peer`/`-tracker`/
  `-dht` needed). It fails only when peers **and** seeds are both
  exhausted with pieces missing.
- Pieces landed from a seed are announced to connected peers with
  `have`, so a leecher bootstrapped from the web immediately starts
  serving the swarm.
- `get` reports web-seed pieces, bytes and failed fetches in its
  transfer summary.

## Limits and honest notes

- URLs with embedded credentials or fragments are rejected: seed
  URLs get pasted into magnet links and shell history, so they must
  never carry a secret. Query strings (signed CDN URLs) are fine.
- A web seed cannot serve the **manifest**. A bare magnet link
  with only a `ws` hint still needs a peer, tracker or DHT node
  for metadata, unless an earlier `get` cached the manifest in the
  piece store.
- Range-ignoring servers cost bandwidth: each piece request
  re-downloads the stream prefix before it. Prefer a host with
  range support (nginx, Apache, S3, GitHub raw, most CDNs).
- Per-piece requests time out after 60 s, so a hung server cannot
  hold a worker forever; its pieces fall back to other sources.
