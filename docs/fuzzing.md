# Fuzzing

Every input a stranger controls has a Go fuzz target. The parsers
below all face untrusted bytes in normal operation — a pasted magnet
link, a manifest served by an unknown peer, wire frames from a
hostile connection, a downloaded blocklist, an announce POST from
the open internet — so each one is held to the same contract:
**never panic, and anything accepted must round-trip.**

| Target | Package | Untrusted input | Invariant beyond no-panic |
| --- | --- | --- | --- |
| `FuzzParse` | `internal/magnet` | pasted magnet URI | `Parse(l.String())` equals `l` |
| `FuzzDecode` | `internal/manifest` | manifest JSON from a peer | accepted ⇒ validates; `Encode`→`Decode` keeps the root hash |
| `FuzzReadMessage` | `internal/peer` | wire frames | accepted ⇒ re-encodes identically; every payload accessor is panic-free |
| `FuzzReadHandshake` | `internal/peer` | first bytes of a connection | accepted ⇒ non-zero peer ID, re-encodes identically |
| `FuzzNormalizePeerAddr` | `internal/peer` | gossiped peer addresses | canonical form is a fixed point (what dedupe relies on) |
| `FuzzRootHashFromHex` | `internal/peer` | hex root hash text | accepted ⇒ exactly 64 hex chars |
| `FuzzParse` | `internal/blocklist` | downloaded blocklist file | counts agree; an allow exception always wins |
| `FuzzAnnounceHandler` | `internal/tracker` | `/announce` POST body | always a JSON answer, sane status, duplicate-free peer list |

## Running

The seed corpora run as ordinary tests, so `go test ./...` (and CI)
already exercises every seed plus every regression input ever found:

```sh
go test ./...
```

To fuzz for real, pick a target and give it time:

```sh
go test ./internal/peer/ -run '^$' -fuzz FuzzReadMessage -fuzztime=60s
go test ./internal/magnet/ -run '^$' -fuzz FuzzParse -fuzztime=60s
```

When the fuzzer finds a failure it writes the input to
`testdata/fuzz/<Target>/` in that package. **Commit that file with
the fix** — it becomes a permanent regression test that runs in CI
forever, no fuzzing required.

## Found so far

- A magnet link with a bare empty hint (`&tr` with no value) parsed
  to a non-nil empty tracker slice instead of `nil`, so the link
  differed from its own `String` → `Parse` round trip. Fixed in
  `dedupe`; the corpus entry is
  `internal/magnet/testdata/fuzz/FuzzParse/f425247803701af1`.
