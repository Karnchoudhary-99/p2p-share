# Multiple trackers

One tracker is a single point of failure for discovery: if it is
down, or a seeder announced somewhere else, a leecher that only
asks that tracker finds nobody — even though the swarm is alive.
So `-tracker` is repeatable everywhere it appears, and every
tracker named is actually used:

```sh
p2p-share seed -tracker http://a.example:6969 \
               -tracker http://b.example:6969 \
               hello.manifest.json hello.txt

p2p-share get  -tracker http://a.example:6969 \
               -tracker http://b.example:6969 \
               hello.manifest.json
```

## Seeding

`seed` announces to **all** the trackers, refreshes each on that
tracker's own interval, and withdraws (`stopped`) from all of
them on shutdown — Ctrl-C or a seed goal alike. Each tracker
fails on its own: one being down is reported by name
(`tracker http://… announce failed (seeding continues, will
retry)`) and never stops the announces to the others, let alone
the seeding. `get -seed-after` does the same with the trackers
the download used, including any from the magnet link.

## Downloading

`get` asks **all** the trackers — in parallel, so a dead one
costs its timeout alongside the others, not in front of them —
and merges the peer lists, duplicates removed. Seeders split
across trackers are all found; earlier, the first tracker to
answer won and peers registered only elsewhere were invisible.
A tracker that fails is reported by name and skipped; discovery
only fails when *every* tracker failed, and then the error names
each one. Explicit `-peer` addresses and web seeds still carry
the download when discovery fails entirely.

Magnet links already carry several trackers as `tr` hints; they
merge with the `-tracker` flags into one list, flags first.

## Details

- Command-line tracker URLs are validated before any import,
  listen or download starts: a typo (`-tracker 127.0.0.1:6969`,
  missing the scheme) fails fast naming the flag, instead of
  seeding happily while announcing nowhere.
- Spellings of the same tracker collapse to one:
  `http://host:6969`, `http://host:6969/` and
  `http://host:6969/announce` announce and query once, not three
  times. The same collapsing applies to magnet hints, except a
  malformed hint never fails the list — it is reported per
  tracker during discovery and the rest still answer.
- Trackers stay untrusted (see [tracker.md](tracker.md)): more
  trackers means more candidate addresses, never more trust.
  Piece hashes still decide what is accepted, so a hostile
  tracker can waste dials but cannot corrupt a download.
- There is no tracker *tiers* or failover ordering like
  BitTorrent's announce-list: all trackers are equal and all are
  asked, because the lists are short and a query is one small
  HTTP request. If that ever stops being true, tiers belong in
  the magnet format, not in flag order.
