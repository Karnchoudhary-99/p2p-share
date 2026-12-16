#!/usr/bin/env bash
# End-to-end signed-manifest demo.
#
# Builds p2p-share, creates a publisher key, signs a manifest at
# creation, seeds it, and downloads through the magnet link — whose
# x.pk pin must be enforced and reported. Then the negative cases:
# a wrong -trusted-key is refused, and a manifest renamed after
# signing no longer loads. Everything runs in a temp dir; nothing
# is left behind.
set -euo pipefail

cd "$(dirname "$0")/.."
WORK="$(mktemp -d)"
SEED_PORT="${SEED_PORT:-16888}"
PIDS=()
cleanup() {
  for pid in "${PIDS[@]:-}"; do
    kill "$pid" 2>/dev/null || true
  done
  rm -rf "$WORK"
}
trap cleanup EXIT

echo "== building =="
go build -o "$WORK/p2p-share" ./cmd/p2p-share
BIN="$WORK/p2p-share"

echo "== creating a publisher key =="
"$BIN" keygen -o "$WORK/publisher.key" | tee "$WORK/keygen.log"
PUBKEY="$(sed -n 's/^public key: //p' "$WORK/keygen.log")"
[ -n "$PUBKEY" ] || { echo "no public key printed" >&2; exit 1; }
# keygen must refuse to overwrite the key it just made.
if "$BIN" keygen -o "$WORK/publisher.key" 2>/dev/null; then
  echo "keygen overwrote an existing key" >&2
  exit 1
fi
echo "keygen refuses to overwrite an existing key"

echo "== creating and signing a manifest (64 KiB pieces) =="
mkdir -p "$WORK/get"
head -c 320000 /dev/urandom >"$WORK/hello.bin"
"$BIN" manifest -piece-size 65536 -sign-key "$WORK/publisher.key" \
  -o "$WORK/hello.manifest.json" "$WORK/hello.bin" | tee "$WORK/manifest.log"
grep -q "x.pk=$PUBKEY" "$WORK/manifest.log" || {
  echo "magnet link does not pin the signer; log:" >&2
  cat "$WORK/manifest.log" >&2
  exit 1
}
"$BIN" show "$WORK/hello.manifest.json" | grep -q "signature: ed25519, verified"

echo "== seeding on 127.0.0.1:$SEED_PORT =="
(cd "$WORK" && exec "$BIN" seed -addr "127.0.0.1:$SEED_PORT" \
  -trusted-key "$PUBKEY" hello.manifest.json hello.bin) >"$WORK/seed.log" 2>&1 &
PIDS+=($!)
for _ in $(seq 1 50); do
  grep -q "seeding" "$WORK/seed.log" && break
  sleep 0.2
done
grep -q "publisher signature verified" "$WORK/seed.log" || {
  echo "seeder did not verify the publisher; log:" >&2
  cat "$WORK/seed.log" >&2
  exit 1
}

echo "== downloading through the pinned magnet link =="
LINK="$("$BIN" magnet -peer "127.0.0.1:$SEED_PORT" "$WORK/hello.manifest.json")"
(cd "$WORK/get" && "$BIN" get -o "$WORK/hello-copy.bin" "$LINK") | tee "$WORK/get.log"
grep -q "publisher signature verified" "$WORK/get.log" || {
  echo "magnet pin was not enforced/reported; log:" >&2
  cat "$WORK/get.log" >&2
  exit 1
}
cmp "$WORK/hello.bin" "$WORK/hello-copy.bin"
echo "pinned magnet download byte-identical"

echo "== a wrong trusted key is refused =="
WRONG="$(printf 'ab%.0s' $(seq 1 32))"
if (cd "$WORK/get" && "$BIN" get -trusted-key "$WRONG" \
  -peer "127.0.0.1:$SEED_PORT" -o "$WORK/nope.bin" \
  "$WORK/hello.manifest.json") 2>"$WORK/wrong.log"; then
  echo "download with a wrong trusted key succeeded" >&2
  exit 1
fi
grep -q "untrusted key" "$WORK/wrong.log"
[ ! -e "$WORK/nope.bin" ]
echo "wrong trusted key refused, nothing written"

echo "== a manifest renamed after signing no longer loads =="
sed 's/"name": "hello.bin"/"name": "evil.bin"/' \
  "$WORK/hello.manifest.json" >"$WORK/tampered.manifest.json"
if "$BIN" show "$WORK/tampered.manifest.json" 2>"$WORK/tampered.log"; then
  echo "tampered signed manifest loaded" >&2
  exit 1
fi
grep -q "signature does not verify" "$WORK/tampered.log"
echo "tampered signed manifest rejected"
