#!/usr/bin/env bash
# End-to-end peer-exchange demo: discovery with no tracker, no DHT.
#
# A seeder serves a file. A first leecher downloads slowly
# (-max-download 32KB) while listening, so it stays in the swarm.
# A second leecher is told ONLY the first leecher's address — it
# has never heard of the seeder. Peer exchange fixes that: the
# first leecher gossips the seeder's address, the second leecher
# dials it, and the download completes fast despite starting from
# a peer that holds only a few pieces. The script asserts the
# second leecher started with 1 peer, reported dialling a
# gossiped peer, and produced a byte-identical copy.
# Everything runs in a temp dir; nothing is left behind.
set -euo pipefail

cd "$(dirname "$0")/.."
WORK="$(mktemp -d)"
SEED_PORT="${SEED_PORT:-16891}"
FIRST_PORT="${FIRST_PORT:-16892}"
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

echo "== creating a file and its manifest =="
mkdir -p "$WORK/first" "$WORK/second"
head -c 512000 /dev/urandom >"$WORK/hello.bin"
"$BIN" manifest -piece-size 16384 -o "$WORK/hello.manifest.json" "$WORK/hello.bin"

echo "== seeding on 127.0.0.1:$SEED_PORT =="
(cd "$WORK" && exec "$BIN" seed -addr "127.0.0.1:$SEED_PORT" \
  hello.manifest.json hello.bin) >"$WORK/seed.log" 2>&1 &
PIDS+=($!)
for _ in $(seq 1 50); do
  grep -q "seeding" "$WORK/seed.log" && break
  sleep 0.2
done
grep -q "seeding" "$WORK/seed.log" || {
  echo "seeder never started; log:" >&2
  cat "$WORK/seed.log" >&2
  exit 1
}

echo "== first leecher: slow download, listening on 127.0.0.1:$FIRST_PORT =="
(cd "$WORK/first" && exec "$BIN" get -peer "127.0.0.1:$SEED_PORT" \
  -listen "127.0.0.1:$FIRST_PORT" -max-download 32KB \
  -o "$WORK/first-copy.bin" "$WORK/hello.manifest.json") >"$WORK/first.log" 2>&1 &
PIDS+=($!)
for _ in $(seq 1 50); do
  grep -q "listening" "$WORK/first.log" && break
  sleep 0.2
done
grep -q "listening" "$WORK/first.log" || {
  echo "first leecher never listened; log:" >&2
  cat "$WORK/first.log" >&2
  exit 1
}
# Give the first leecher a moment to connect to the seeder, so it
# knows the seeder's address before the second leecher asks.
sleep 1

echo "== second leecher: knows only the first leecher =="
(cd "$WORK/second" && "$BIN" get -peer "127.0.0.1:$FIRST_PORT" \
  -o "$WORK/second-copy.bin" "$WORK/hello.manifest.json") >"$WORK/second.log" 2>&1
cat "$WORK/second.log"
grep -q "1 peer(s)" "$WORK/second.log" || {
  echo "second leecher did not start with exactly one peer" >&2
  exit 1
}
grep -q "peer exchange: learned" "$WORK/second.log" || {
  echo "second leecher did not report peer exchange" >&2
  exit 1
}
grep -q "dialed 1" "$WORK/second.log" || {
  echo "second leecher did not dial the gossiped seeder" >&2
  exit 1
}
cmp "$WORK/hello.bin" "$WORK/second-copy.bin"
echo "second leecher's copy byte-identical"

echo "demo ok: peer exchange introduced the second leecher to the seeder"
