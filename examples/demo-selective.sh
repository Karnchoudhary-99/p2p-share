#!/usr/bin/env bash
# End-to-end selective-download demo: fetch part of a shared tree.
#
# Builds p2p-share, creates a small tree, seeds it, downloads only
# disc2 plus the liner notes with `get -only`, and verifies those
# files are byte-identical while the unselected disc1 never appears
# in the output. Everything runs in a temp dir; nothing is left
# behind.
set -euo pipefail

cd "$(dirname "$0")/.."
WORK="$(mktemp -d)"
SEED_PORT="${SEED_PORT:-16883}"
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

echo "== downloading only disc2 + notes.txt =="
(cd "$WORK/get" && "$BIN" get -peer "127.0.0.1:$SEED_PORT" \
  -only disc2 -only notes.txt \
  -o "$WORK/album-part" "$WORK/album.manifest.json")

echo "== verifying =="
cmp "$WORK/album/disc2/track.bin" "$WORK/album-part/disc2/track.bin"
cmp "$WORK/album/notes.txt" "$WORK/album-part/notes.txt"
if [ -e "$WORK/album-part/disc1" ]; then
  echo "unselected disc1 was downloaded" >&2
  exit 1
fi
find "$WORK/album-part" -type f | sort
echo "demo ok: only the selected files were downloaded, byte-identical"
