# Seed goals and seed-after-download

Seeding used to end only at Ctrl-C, and a leecher left the swarm
the moment its download finished — taking every piece it had just
fetched with it. Seed goals give both an honourable stopping
rule: serve until you have given back a chosen multiple of the
content, or for a chosen duration, then stop gracefully on your
own. Implemented in `internal/swarm/seedgoal.go`, wired up in
`cmd/p2p-share/seedgoal.go`.

## The two commands

```sh
# Seed until the content has been uploaded twice over, or 2 hours
# pass, whichever comes first:
p2p-share seed -until-ratio 2 -seed-time 2h hello.manifest.json hello.txt

# Download, then keep seeding until ratio 1 instead of exiting:
p2p-share get -peer 127.0.0.1:6881 -seed-after -until-ratio 1 hello.manifest.json
```

- `seed -until-ratio n` / `-seed-time d` stop the seeder when the
  goal is met. Neither flag means the old behaviour: seed until
  Ctrl-C.
- `get -seed-after` keeps serving after the download is assembled
  and verified, under the same goal flags. Without a goal it seeds
  until Ctrl-C. Goal flags without `-seed-after` are rejected —
  in `get` there is no seeding phase for them to stop, and silently
  ignoring them would hide a typo.
- `-seed-after` listens on `-listen` if given, else `:6881` (the
  `seed` default). The listener runs during the download too, so
  the node is reachable and gossiped about before it finishes.
  When the store is already complete, `-seed-after` needs no
  peers at all: it assembles from the store and goes straight to
  seeding.

## What "ratio" means here

Ratio is **uploaded bytes divided by content size** — "ratio 2"
is uploading the content twice over. It is deliberately not
uploaded/downloaded: a pure seeder downloads nothing, so that
ratio would be undefined exactly where a seed goal matters most.
The same definition serves a leecher seeding after its download.

- Uploads during the download count toward a `-seed-after` ratio.
  They served the swarm exactly as seeding-phase uploads do, so a
  leecher that already uploaded its goal while downloading stops
  immediately instead of seeding pointlessly.
- With `-only`, the ratio is against the selected bytes — what was
  actually fetched and is held for serving.
- Uploaded bytes are the node's lifetime upload total: piece and
  block bytes, plus manifest metadata served to magnet leechers.
- The byte target rounds up, so a fractional target is never
  declared met early.
- Empty content has no ratio: there is nothing to upload, so the
  ratio half never fires and only `-seed-time` (or Ctrl-C) stops
  such a seeder. The banner says so instead of promising a stop
  that cannot happen.

## How stopping works

When either half of the goal fires, shutdown is the graceful path
Ctrl-C always took, plus a drain:

1. The listener closes and tracker/DHT announces withdraw
   (tracker `stopped` event, known-nodes file saved), so no new
   peer is sent here.
2. Peers still downloading from this node — connected and
   interested — are let finish, up to 30 seconds. A ratio that
   fires halfway through someone's download does not cut them
   mid-transfer; they complete, disconnect, and only then does
   the process exit. The final ratio can therefore exceed the
   goal: the goal is a stopping rule, not a byte-exact cap.
3. Uninterested peers (fellow seeders) never hold shutdown open,
   and the drain is capped: a leecher nowhere near done is
   disconnected when the cap expires. The goal is not a promise
   to complete every leecher.
4. Final totals print with the reason:
   `seed goal reached (ratio): uploaded 12.5 KiB (ratio 1.00 of 1.00), …`

Ctrl-C skips the drain — an interrupt means stop now.

During the seeding phase a `-seed-after` node also reconnects to
the peers it downloaded from and any peer exchange taught it, and
re-announces to the trackers/DHT it discovered through, so the
swarm can find it and it can introduce the next leecher to the
rest. A tracker or DHT outage during this phase is reported and
never fatal, as in `seed`.

## Status output

The banner names the goal and the byte target it implies
(`seeding … — until ratio 2.00 (upload 25.0 KiB) or 2h0m0s,
whichever comes first`), periodic status lines carry the current
ratio, and the stop line names which half fired. There is no
silent auto-stop: if the process ended by itself, the output says
why.
