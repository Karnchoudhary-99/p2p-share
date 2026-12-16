# Signed manifests

A manifest can carry a publisher signature: Ed25519, opt-in, in
`internal/manifest/sign.go`. The root hash proves a download is
the content the manifest names; a signature proves the manifest
itself came from a publisher you trust.

## Why

Without a signature, trust in a manifest is trust in wherever you
got it — a file someone sent you, or (for magnet links) the first
peer that answered a metadata request. The magnet root hash pins
the content, so a peer cannot substitute different bytes for the
same link. But whoever creates a link chooses its root: nothing
distinguishes "the publisher's release" from "someone else's
repack" unless the manifest is signed and the leecher pins the
publisher's key.

## Keys

```sh
p2p-share keygen -o publisher.key
# private key written to publisher.key (keep it secret; ...)
# public key: <64 hex chars>
# fingerprint: <SHA-256 of the public key, hex>
```

The private key file holds the hex-encoded 32-byte seed, is
created with `0600` permissions, and `keygen` refuses to overwrite
an existing file — overwriting a publisher key would orphan every
manifest signed with it. The seed rebuilds the key, so the file is
exactly as secret as the key itself: back it up like one, share it
with nobody. There is no recovery and no revocation list; a lost
key means a new identity, a leaked key means anyone can sign as
you. Publish the public key (or its fingerprint, for humans to
compare) wherever your users already trust you.

## Signing

```sh
p2p-share manifest -sign-key publisher.key -o release.manifest.json ./release
p2p-share sign -key publisher.key release.manifest.json   # in place, or -o out.json
p2p-share show release.manifest.json                      # signer + fingerprint
```

Signing does not change the root hash: a signed and an unsigned
copy of the same manifest are the same swarm. The signature covers
a domain-separated canonical payload — name, size, piece size,
root hash, the multi-file table, piece count, all length-prefixed
— so renaming or resizing a signed manifest breaks it even where
the root alone would not notice.

A signed manifest altered after signing fails validation
everywhere a manifest is loaded or received (`Load`, `Decode`,
metadata exchange), not just where a caller remembers to check.
An unsigned manifest stays valid: signing is opt-in, and old
manifests keep working.

## Verifying: `-trusted-key` and the magnet pin

```sh
p2p-share get -trusted-key <publisher-public-key-hex> -peer host:port release.manifest.json
p2p-share seed -trusted-key <publisher-public-key-hex> release.manifest.json ./release
```

`-trusted-key` (repeatable, for key rotation or several trusted
publishers) requires the manifest to be signed by one of the
named keys. Unsigned, wrongly signed, or malformed-key inputs
fail before any piece moves, and a successful check is reported
with the signer and fingerprint — trust decisions are visible,
never silent.

A magnet link built from a signed manifest pins its signer
automatically as `x.pk=<public-key-hex>` (see
[magnet.md](magnet.md)), and `get` always enforces that pin
alongside any `-trusted-key` flags. The link then pins both the
content (`xt`) and who released it. A fetched manifest that fails
the pin is refused and **not cached**, so the next run cannot
inherit it as "already fetched"; a cached manifest that fails a
newly required pin is ignored and a signed copy fetched instead.
A malformed or duplicated `x.pk` is rejected at parse time rather
than dropped into an unpinned download.

## Limits, plainly

- A signature proves the key holder released this manifest. It
  says nothing about whether the content is safe, legal, or what
  the name claims — only that it is the publisher's bytes.
- Trust still starts out of band: a `-trusted-key` value or magnet
  link from an untrusted source pins an attacker's key just as
  firmly. Compare fingerprints through a channel you trust.
- No timestamps, expiry, or revocation. A signature is valid
  forever; rotating keys means publishing a new key and signing
  new manifests, with `-trusted-key` accepting both during the
  overlap.
