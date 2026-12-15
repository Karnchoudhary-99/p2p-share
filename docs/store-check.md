# Store check and repair

Day to day, `get` and `seed` trust piece-file *presence*: a piece
counts as held when `<index>.piece` exists in
`.p2p-share/<root>/`. That keeps resume and serving cheap, but it
cannot see silent on-disk corruption — bit rot, a truncated copy of
the store directory, another program writing into it. A download
would believe itself complete and only fail at assembly time; a
seeder would discover the damage one peer request at a time.

`check` is the explicit deep verification, and `-repair` is the
safe cleanup. Implemented in `internal/store/audit.go` and
`cmd/p2p-share/check.go`.

```sh
p2p-share check [-dir pieces] [-repair] [-json] <manifest.json>
```

## What the audit does

- **Re-hashes every held piece**, streaming through SHA-256 so a
  piece larger than the 16 MiB wire cap costs no large allocation.
  A piece file with the wrong size or a hash mismatch is reported
  as corrupt, with the reason.
- **Replays every partial** (`<index>.partial`) against the block
  grid recorded in its own header: usable partials report how many
  blocks they hold; a torn tail (crash mid-append) is named but the
  complete records still resume; a partial whose piece already
  landed whole is stale; anything that does not replay cleanly is
  unusable. The audit read is size-capped, so a tampered oversized
  partial cannot exhaust memory.
- **Names the clutter**: leftover `.put-*` temp files from an
  interrupted write, and orphan files the store does not recognise
  (including piece files for indexes this manifest does not have).
  The cached `manifest.json` from a magnet download is a known
  file, not an orphan.
- **Reports progress**: verified pieces/bytes and percent, plus the
  missing piece list. Missing pieces are an interrupted download,
  not damage.

The audit is read-only and a store directory that was never created
reports 0% without being created as a side effect.

## Exit codes

- Incomplete but undamaged: progress report, exit 0.
- Complete and verified: exit 0.
- Damaged (corrupt piece, stale/unusable partial, leftover temp):
  exit non-zero, so scripts can gate on it. Orphan files are
  warnings only and never affect the exit code.

## Repair

`-repair` removes exactly what the audit proved bad, then re-checks
and prints the resulting state:

- corrupt piece files — so the next `get` re-fetches them instead
  of trusting their presence, and a seeder stops offering them;
- stale and unusable partials;
- leftover `.put-*` temp files;
- torn tails on usable partials are truncated in place, keeping
  the saved blocks resumable.

Orphan files are **never** deleted — they are not the store's to
judge. Repair holds the store lock across audit and removal, so a
concurrent `Put` cannot be mid-write while its temp file is judged
leftover garbage.

## JSON

`-json` prints `{"audit": {...}}`, plus `"repair"` and `"after"`
(the post-repair audit) when `-repair` ran. Slice fields render as
`[]`, never `null`, so consumers need no null checks.
