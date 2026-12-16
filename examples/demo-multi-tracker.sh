#!/usr/bin/env bash
# End-to-end multiple-trackers demo.
#
# Two trackers run side by side. The seeder announces to the
# second one only (plus a dead third address), so the first
# tracker knows nothing about the swarm. The leecher asks all
# three — dead, empty, and the one that knows — and must still
# find the seeder: discovery asks every tracker and merges the
# answers instead of stopping at the first that replies.
# Everything runs in a temp dir; nothing is left behind.
set -euo pipefail

cd "$(dirname "$0")/.."
WORK="$(mktemp -d)"
SEED_PORT="${SEED_PORT:-16891}"
TRACKER_A_PORT="${TRACKER_A_PORT:-16971}"
TRACKER_B_PORT="${TRACKER_B_PORT:-16972}"
PIDS=()
cleanup() {
  for pid in "${PIDS[@]:-}"; do
    kill "$pid" 2>/dev/null || true
  done
  rm -rf "$WORK"
}
trap cleanup EXIT

wait_for() { # logfile pattern what
  for _ in $(seq 1 50); do
    grep -q "$2" "$1" && return 0
    sleep 0.2
  done
  echo "$3 never happened; log:" >&2
  cat "$1" >&2
  exit 1
}

echo "== building =="
go build -o "$WORK/p2p-share" ./cmd/p2p-share
BIN="$WORK/p2p-share"

echo "== creating a file and its manifest (64 KiB pieces) =="
mkdir -p "$WORK/get"
head -c 320000 /dev/urandom >"$WORK/hello.bin"
"$BIN" manifest -piece-size 65536 -o "$WORK/hello.manifest.json" "$WORK/hello.bin"

echo "== starting two trackers (A :$TRACKER_A_PORT, B :$TRACKER_B_PORT) =="
"$BIN" tracker -addr "127.0.0.1:$TRACKER_A_PORT" >"$WORK/tracker-a.log" 2>&1 &
PIDS+=($!)
"$BIN" tracker -addr "127.0.0.1:$TRACKER_B_PORT" >"$WORK/tracker-b.log" 2>&1 &
PIDS+=($!)
wait_for "$WORK/tracker-a.log" "tracker listening" "tracker A start"
wait_for "$WORK/tracker-b.log" "tracker listening" "tracker B start"

echo "== seeding, announcing to tracker B and a dead address only =="
(cd "$WORK" && exec "$BIN" seed -addr "127.0.0.1:$SEED_PORT" \
  -tracker "http://127.0.0.1:1" \
  -tracker "http://127.0.0.1:$TRACKER_B_PORT" \
  hello.manifest.json hello.bin) >"$WORK/seed.log" 2>&1 &
PIDS+=($!)
wait_for "$WORK/seed.log" "announced to tracker http://127.0.0.1:$TRACKER_B_PORT" "announce to tracker B"
grep -q "127.0.0.1:1" "$WORK/seed.log" || {
  echo "dead tracker not named in seed log:" >&2
  cat "$WORK/seed.log" >&2
  exit 1
}
echo "seeder announced to B; the dead tracker was named, seeding continued"

echo "== downloading, asking dead + empty A + B (no -peer) =="
(cd "$WORK/get" && "$BIN" get \
  -tracker "http://127.0.0.1:1" \
  -tracker "http://127.0.0.1:$TRACKER_A_PORT" \
  -tracker "http://127.0.0.1:$TRACKER_B_PORT" \
  -o "$WORK/hello-copy.bin" \
  "$WORK/hello.manifest.json") | tee "$WORK/get.log"
grep -q "continuing with the others" "$WORK/get.log" || {
  echo "dead tracker not reported by get; log:" >&2
  cat "$WORK/get.log" >&2
  exit 1
}
grep -q "tracker returned 1 peer(s)" "$WORK/get.log" || {
  echo "expected exactly the one seeder from tracker B; log:" >&2
  cat "$WORK/get.log" >&2
  exit 1
}
cmp "$WORK/hello.bin" "$WORK/hello-copy.bin"
echo "multi-tracker download byte-identical"
