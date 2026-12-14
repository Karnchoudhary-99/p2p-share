# Download scheduling

How a leecher decides what to request, from whom, and what happens
when a peer is slow. Implemented in `internal/swarm/download.go`;
the wire messages are specified in [protocol.md](protocol.md).

## Rarest-first

Every connected peer's bitfield and `have` announcements feed an
availability count per piece. A leecher always requests the missing
piece fewest peers claim (ties broken at random), so a piece held by
a single seeder is copied early instead of being left until last,
when that seeder may be gone. At most 4 requests are in flight per
peer, and — outside endgame — a piece is requested from one peer at
a time. Stored pieces are announced with `have`, and a leecher
serves what it holds, so pieces spread through the swarm instead of
only flowing out of the original seeder.

## Three different timeouts

Slow peers come in three shapes, and each has its own bound:

| Bound | Default | What it catches |
| --- | --- | --- |
| Handshake timeout | 10 s | A peer that never completes the handshake |
| Peer timeout (`PeerTimeout`) | 2 min | A peer that goes completely silent; it is dropped and its pieces return to the pool |
| Request timeout (`RequestTimeout`, CLI `-request-timeout`) | 30 s | A peer that stays connected and talkative but does not answer a particular request |

The request timeout is the one that saves the tail of a download.
When a request goes unanswered for `RequestTimeout`, the piece is
*abandoned*: freed for another peer to fetch, while the original
request is deliberately left outstanding — the slow peer may still
deliver, and re-asking it would only restart its work. The abandoned
request keeps occupying one of that peer's 4 pipeline slots, so a
peer that stopped answering is not fed fresh work it will also sit
on. Whichever copy arrives first wins; the other request is then
withdrawn with a `cancel` message.

If nobody delivers within a second `RequestTimeout` — the peer is
silently ignoring requests while staying connected — the abandoned
request is cancelled outright and the piece returns to the pool for
a fresh request. A corrupt piece is never stored and its sender is
dropped immediately, timeouts notwithstanding.

## Endgame mode

The classic tail problem: near the end, every missing piece is
already in flight from somebody, so most peers sit idle while the
download waits on the single slowest request. In endgame mode —
entered automatically once every missing piece has an active
request outstanding — an idle peer duplicate-requests a remaining
piece instead of waiting. The first copy to arrive is stored and
the duplicate requests are cancelled; a late duplicate copy that
arrives before its cancel lands is verified and discarded.

Endgame trades a little duplicate traffic at the very end for not
waiting on the slowest peer. On a metered link that trade may not be
worth it: pass `-no-endgame` (or set `DownloadOptions.NoEndgame`)
and the tail is fetched strictly one request per piece, with the
request timeout still protecting against a peer that never answers.

## Observability

`Node.Stats()` counts `RequestsTimedOut`, `EndgameDuplicates`, and
`CancelsSent` over the node's lifetime, and `get` prints them when
any are non-zero:

```text
scheduling: 3 request(s) timed out, 2 endgame duplicate(s), 2 cancel(s) sent
```

A healthy download from a healthy swarm prints no scheduling line
at all: no timeouts, and endgame duplicates only if the tail
actually needed racing.
