#!/usr/bin/env bash
# End-to-end multi-file demo: share a directory tree as one swarm.
#
# Builds p2p-share, creates a small tree (nested dirs, an empty
# file), seeds it, downloads it with `get -peer`, and verifies the
# downloaded tree is identical with diff -r plus `verify`.
# Everything runs in a temp dir; nothing is left behind.
set -euo pipefail

cd "$(dirname "$0")/.."
WORK="$(mktemp -d)"
SEED_PORT="${SEED_PORT:-16882}"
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

echo "== creating a tree and its manifest =="
mkdir -p "$WORK/album/disc1" "$WORK/album/disc2"
head -c 50000 /dev/urandom >"$WORK/album/disc1/track.bin"
head -c 30000 /dev/urandom >"$WORK/album/disc2/track.bin"
printf 'liner notes\n' >"$WORK/album/notes.txt"
: >"$WORK/album/empty.txt"
"$BIN" manifest -piece-size 16384 -o "$WORK/album.manifest.json" "$WORK/album"
"$BIN" show "$WORK/album.manifest.json"

echo "== starting seeder on 127.0.0.1:$SEED_PORT =="
mkdir -p "$WORK/seed" "$WORK/get"
(cd "$WORK/seed" && exec "$BIN" seed -addr "127.0.0.1:$SEED_PORT" \
  "$WORK/album.manifest.json" "$WORK/album") >"$WORK/seed.log" 2>&1 &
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
cat "$WORK/seed.log"

echo "== downloading the tree =="
(cd "$WORK/get" && "$BIN" get -peer "127.0.0.1:$SEED_PORT" \
  -o "$WORK/album-copy" "$WORK/album.manifest.json")

echo "== verifying =="
diff -r "$WORK/album" "$WORK/album-copy"
"$BIN" verify "$WORK/album.manifest.json" "$WORK/album-copy"
echo "demo ok: downloaded tree is identical"
