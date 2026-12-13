#!/usr/bin/env bash
# End-to-end demo: tracker + seeder + leecher on localhost.
#
# Builds p2p-share, creates a 300000-byte file, starts a tracker and
# a seeder that announces to it, then downloads with `get -tracker`
# (no -peer: discovery does all the work) and verifies the copy is
# byte-identical. Everything runs in a temp dir; nothing is left
# behind.
set -euo pipefail

cd "$(dirname "$0")/.."
WORK="$(mktemp -d)"
TRACKER_PORT="${TRACKER_PORT:-16969}"
SEED_PORT="${SEED_PORT:-16881}"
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

echo "== creating a 300000-byte file and its manifest =="
head -c 300000 /dev/urandom >"$WORK/original.bin"
"$BIN" manifest -piece-size 16384 -o "$WORK/original.manifest.json" "$WORK/original.bin"

echo "== starting tracker on 127.0.0.1:$TRACKER_PORT =="
"$BIN" tracker -addr "127.0.0.1:$TRACKER_PORT" >"$WORK/tracker.log" 2>&1 &
PIDS+=($!)

echo "== starting seeder on 127.0.0.1:$SEED_PORT (announces to tracker) =="
mkdir -p "$WORK/seed" "$WORK/get"
(cd "$WORK/seed" && exec "$BIN" seed -addr "127.0.0.1:$SEED_PORT" \
  -tracker "http://127.0.0.1:$TRACKER_PORT" \
  "$WORK/original.manifest.json" "$WORK/original.bin") >"$WORK/seed.log" 2>&1 &
PIDS+=($!)

# Wait until the seeder has actually announced, so discovery can work.
for _ in $(seq 1 50); do
  grep -q "announced to tracker" "$WORK/seed.log" && break
  sleep 0.2
done
grep -q "announced to tracker" "$WORK/seed.log" || {
  echo "seeder never announced; seed log:" >&2
  cat "$WORK/seed.log" >&2
  exit 1
}
cat "$WORK/seed.log"

echo "== downloading via tracker discovery (no -peer) =="
(cd "$WORK/get" && "$BIN" get -tracker "http://127.0.0.1:$TRACKER_PORT" \
  -o "$WORK/downloaded.bin" "$WORK/original.manifest.json")

echo "== verifying =="
cmp "$WORK/original.bin" "$WORK/downloaded.bin"
"$BIN" verify "$WORK/original.manifest.json" "$WORK/downloaded.bin"
echo "demo ok: downloaded copy is byte-identical"
