# Tracker protocol

Peer discovery for p2p-share. A tracker is a small HTTP service that
answers one question — "who is serving this manifest root hash right
now?" — and nothing else. It never sees file data, piece hashes, or
file names.

```
seed -tracker http://host:6969 ──announce(addr, complete)──▶ tracker
get  -tracker http://host:6969 ──announce(query)───────────▶ tracker
                                  ◀── peers: [addr, ...] ───
get ──────────────── piece exchange (docs/protocol.md) ─────▶ seed
```

## Endpoints

### `POST /announce`

Request (JSON, at most 8 KiB, unknown fields rejected):

| Field       | Type   | Meaning                                                        |
|-------------|--------|----------------------------------------------------------------|
| `root_hash` | string | Manifest root hash, hex-encoded SHA-256 (required).            |
| `addr`      | string | `host:port` other peers should dial. Omit for a query-only announce (a leecher that is not listening); query-only announcers are never registered or handed out. |
| `event`     | string | `started`, `stopped`, or omitted for a refresh/query.         |
| `complete`  | bool   | The announcer holds every piece (a seeder).                    |

Response (`200`, JSON):

| Field              | Type     | Meaning                                             |
|--------------------|----------|-----------------------------------------------------|
| `peers`            | []string | Other peers' addresses, sorted, at most 50. The announcer's own address is never included. |
| `interval_seconds` | int      | How often to re-announce (default 30).              |
| `complete`         | int      | Registered seeders in the swarm.                    |
| `incomplete`       | int      | Registered non-seeders in the swarm.                |

Errors are `{"error": "..."}` with `400` for a malformed announce
and `503` when a swarm or the tracker itself is at capacity
(200 peers per swarm, 10,000 swarms).

### `GET /healthz`

`{"status":"ok","swarms":N,"peers":M}` — liveness plus registry size.

## Lifecycle

- `started` registers the peer; a plain announce refreshes it.
- Entries expire after the TTL (default 90 s) without a refresh, so a
  crashed or killed peer leaves the swarm on its own. Clients
  re-announce at the tracker's interval (default 30 s, so one lost
  announce is harmless).
- `stopped` removes the peer immediately; seeders send it on a clean
  Ctrl-C shutdown.
- Swarms are keyed by root hash and fully isolated: announcing one
  file never reveals peers of another.
- Querying an unknown root hash returns an empty peer list and
  creates no tracker state.

## Trust model

The tracker is untrusted. It can return stale, wrong, or hostile
addresses; the worst case is a wasted connection. It cannot corrupt
a download: the wire handshake pins the manifest root hash and every
piece is SHA-256-verified against the manifest before it is stored
(see [protocol.md](protocol.md)). Clients additionally drop any
returned "peer" that is not a dialable `host:port`.

`-tracker` is repeatable on both `seed` and `get`: a seeder
announces to every tracker named, a leecher asks every tracker
and merges the peer lists, and one tracker being down never
hides the others (see [multi-tracker.md](multi-tracker.md)).

A tracker outage is not fatal either: `seed` keeps serving direct
`-peer` connections and retries announces, and `get` falls back to
its `-peer` list when discovery fails.

## Running one

```sh
p2p-share tracker -addr :6969            # TTL 90s, interval 30s
p2p-share seed -tracker http://127.0.0.1:6969 hello.manifest.json hello.txt
p2p-share get  -tracker http://127.0.0.1:6969 hello.manifest.json
```

A seeder behind NAT can register a reachable address with
`seed -announce host:port`; by default the listen address is
announced (a wildcard bind becomes loopback, for local demos).
