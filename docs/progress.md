# Download progress

`get` reports progress on one carriage-return line, redrawn as
pieces land:

```
12/16 pieces (75.0%, 768 B/1000 B) 64 B/s ETA 4s
```

Pieces held of wanted, byte percent, exact bytes held of wanted,
the smoothed download speed, and the ETA at that speed.

## Exact bytes, not estimates

Progress counts bytes from the manifest's per-piece lengths, so
the short final piece counts for what it is and a selective
download (`-only`) reports progress toward the selected subset,
not the whole tree. A snapshot fires after every newly stored
wanted piece, whichever path delivered it — a whole piece from a
peer, an assembled block piece, or a web-seed fetch — so the line
cannot drift from what the store actually holds. Pieces served
to other peers do not move it: only the wanted set counts.

## Speed and ETA

The speed is an exponentially smoothed rate (time constant
5 seconds): a burst or a stall moves it over seconds rather
than instantly, so the ETA does not swing wildly between
pieces. Two honesty rules:

- **Resumed bytes are not speed.** The first snapshot only sets
  the baseline; pieces an interrupted download already held
  never inflate the rate or shrink the ETA.
- **Unknown is shown as unknown.** Pieces land in bursts, so
  the gap between the first two snapshots says nothing about
  speed; the first rate is the plain average over a half-second
  measuring window, and until then the line shows
  `--/s ETA --`, never a fabricated zero or a burst fantasy. A complete
  download always shows `ETA 0s`; a sub-second ETA on an
  incomplete one shows `<1s`.

ETA units round before they scale: 59.6 seconds is `1m00s`,
never `60s`.

## Throttling and -quiet

Redraws are throttled to one per 200 ms — a fast swarm landing
hundreds of small pieces a second would otherwise spend its
time on terminal I/O, and redirected output would bloat with
carriage-return lines. The first and final snapshots always
print, and the tracker observes every snapshot even when a
redraw is skipped, so throttling never distorts the speed.

`-quiet` suppresses the progress line entirely, for scripts and
redirected output. The opening line and the final transfer
summary still print, so a quiet run still says what it did:

```
$ p2p-share get -quiet -peer 127.0.0.1:6881 file.manifest.json
downloading file.bin: 16 pieces missing, 1 peer(s), 0 web seed(s), rarest-first order
transferred: downloaded 1000 B, uploaded 0 B in 12ms (avg 78.1 KiB/s down)
```

See `examples/demo-progress.sh` for both modes end to end.
