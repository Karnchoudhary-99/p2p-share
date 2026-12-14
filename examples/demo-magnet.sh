#!/usr/bin/env bash
# End-to-end magnet-link demo: share with nothing but a link.
#
# Builds p2p-share, seeds a file, mints a magnet link carrying only
# a peer hint, and downloads in a clean directory that never sees
# the manifest file — the leecher fetches the manifest from the
# seeder and verifies it against the root hash in the link. Then
# the seeder is stopped and the bare link (no hints) re-assembles
# from the cached manifest + complete piece store, offline.
# Everything runs in a temp dir; nothing is left behind.
set -euo pipefail

cd "$(dirname "$0")/.."
WORK="$(mktemp -d)"
SEED_PORT="${SEED_PORT:-16884}"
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

echo "== creating a file and its manifest (seeder side only) =="
head -c 300000 /dev/urandom >"$WORK/hello.bin"
"$BIN" manifest -piece-size 16384 -o "$WORK/hello.manifest.json" "$WORK/hello.bin"

echo "== starting seeder on 127.0.0.1:$SEED_PORT =="
mkdir -p "$WORK/seed" "$WORK/get"
(cd "$WORK/seed" && exec "$BIN" seed -addr "127.0.0.1:$SEED_PORT" \
  "$WORK/hello.manifest.json" "$WORK/hello.bin") >"$WORK/seed.log" 2>&1 &
PIDS+=($!)
for _ in $(seq 1 50); do
  grep -q "seeding" "$WORK/seed.log" && break
  sleep 0.2
done
grep -q "seeding" "$WORK/seed.log" || {
  echo "seeder never started; seed log:" >&2
  cat "$WORK/seed.log" >&2
  exit 1
}

echo "== minting the magnet link (the only thing the leecher gets) =="
LINK="$("$BIN" magnet -peer "127.0.0.1:$SEED_PORT" "$WORK/hello.manifest.json")"
echo "$LINK"

echo "== downloading from the link alone =="
(cd "$WORK/get" && "$BIN" get -o "$WORK/hello-copy.bin" "$LINK")
cmp "$WORK/hello.bin" "$WORK/hello-copy.bin"
echo "download byte-identical"

echo "== stopping seeder; bare link re-assembles offline from cache =="
kill "${PIDS[0]}" 2>/dev/null || true
BARE="$("$BIN" magnet "$WORK/hello.manifest.json")"
(cd "$WORK/get" && "$BIN" get -o "$WORK/hello-again.bin" "$BARE")
cmp "$WORK/hello.bin" "$WORK/hello-again.bin"

echo "demo ok: magnet-only download and offline cache resume verified"
