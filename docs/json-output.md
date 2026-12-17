# JSON output

The reporting commands accept `-json` and print exactly one JSON
document on stdout — nothing else — so scripts never parse human
text:

```
p2p-share manifest [-json] [-piece-size N] [-o out] [-sign-key key] <file|dir>
p2p-share show     [-json] <manifest.json>
p2p-share verify   [-json] <manifest.json> <file|dir>
p2p-share check    [-json] [-dir pieces] [-repair] <manifest.json>
p2p-share magnet   [-json] [-tracker url] [-peer host:port] [-webseed url] <manifest.json>
p2p-share keygen   [-json] [-o keyfile]
p2p-share sign     [-json] -key keyfile [-o out.json] <manifest.json>
p2p-share version  [-json]
```

`seed` and `get` are long-running transfers with progress output;
they do not take `-json`.

## Contract

- **One document.** Stdout is a single indented JSON object.
  Errors still go to stderr, and the exit code still carries the
  verdict: `verify -json` on a corrupt file prints
  `{"ok": false, "error": "..."}` *and* exits non-zero, so
  `verify -json ... && next-step` gates correctly while the detail
  stays machine-readable. `check -json` behaves the same way for a
  damaged store.
- **Stable fields.** Names are snake_case. New fields may be added;
  existing fields are never renamed or repurposed.
- **Lists are `[]`, never `null`**, so consumers can range without
  a null check.
- **Optional means absent.** `signer`/`fingerprint` appear only for
  a signed manifest, `files` only for a tree manifest,
  `manifest_path` only when the command wrote the manifest,
  `trusted_key` only when the magnet link pins a signer, and a
  file's `first_piece`/`last_piece` are omitted for an empty file
  (no piece covers it).
- **No secrets.** `keygen -json` reports where the private key was
  written plus the public key and fingerprint; the private seed
  never appears in output, so captured logs cannot leak the
  publisher identity.

## Shapes

`show` and `manifest` share one summary (`manifest` adds
`manifest_path`):

```json
{
  "name": "hello.txt",
  "size": 1000,
  "piece_size": 64,
  "pieces": 16,
  "root_hash": "…64 hex…",
  "multi_file": false,
  "signed": false,
  "magnet": "magnet:?dn=hello.txt&xt=urn:p2p-share:…"
}
```

A tree manifest adds `"multi_file": true` and a `files` list of
`{path, size, offset, first_piece, last_piece}` — the piece range a
selective `get -only <path>` would fetch, boundary pieces included.
A signed manifest adds `"signed": true`, `signer` and
`fingerprint`, and its `magnet` pins the signer as `x.pk`.

`verify`: `{ok, name, path, pieces, root_hash}` plus `error` when
`ok` is false.

`magnet`: `{magnet, root_hash, name, trackers, peers, web_seeds}`
plus `trusted_key` when signed. The hint lists are parsed back out
of the built link, so they are exactly what is embedded —
duplicates already removed.

`keygen`: `{private_key_path, public_key, fingerprint}`.

`sign`: `{manifest_path, root_hash, signer, fingerprint}`. Signing
never changes the root hash, so the signed manifest joins the same
swarm as the unsigned one.

`check`: `{"audit": {...}}`, plus `repair` and `after` when
`-repair` ran (see [store-check.md](store-check.md)).

`version`: `{version, go_version, os, arch}`, plus `commit`,
`build_time` and `modified` when the toolchain embedded VCS
stamps. `version` is the release stamp, the module version for
`go install` builds, or `dev`.

## Example

```sh
root=$(p2p-share manifest -json -o release.manifest.json ./release | jq -r .root_hash)
p2p-share verify -json release.manifest.json ./release | jq .ok
bash examples/demo-json.sh
```
