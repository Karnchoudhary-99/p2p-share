#!/usr/bin/env bash
# End-to-end seed-goals demo.
#
# Part 1: a seeder with -until-ratio 1 serves one download and
# then stops BY ITSELF — nobody interrupts it — naming the ratio
# it reached. Part 2: a leecher with -seed-after -until-ratio 0.5
# finishes its download, keeps serving, a second leecher downloads
# from it alone, and the first stops by itself once its goal (and
# the drain of the peer it was serving) is done. Both copies must
# be byte-identical. Everything runs in a temp dir.
set -euo pipefail

cd "$(dirname "$0")/.."
WORK="$(mktemp -d)"
SEED_PORT="${SEED_PORT:-16896}"
AFTER_PORT="${AFTER_PORT:-16897}"
PIDS=()
cleanup() {
  for pid in "${PIDS[@]:-}"; do
    kill "$pid" 2>/dev/null || true
  done
  rm -rf "$WORK"
}
trap cleanup EXIT

wait_log() { # file pattern description
  for _ in $(seq 1 100); do
    grep -q "$2" "$1" 2>/dev/null && return 0
    sleep 0.2
  done
  echo "$3; log:" >&2
  cat "$1" >&2
  exit 1
}

wait_exit() { # pid description logfile
  for _ in $(seq 1 150); do
    kill -0 "$1" 2>/dev/null || return 0
    sleep 0.2
  done
  echo "$2 never stopped on its own; log:" >&2
  cat "$3" >&2
  exit 1
}

echo "== building =="
go build -o "$WORK/p2p-share" ./cmd/p2p-share
BIN="$WORK/p2p-share"

echo "== creating a file and its manifest (64 KiB pieces) =="
mkdir -p "$WORK/get" "$WORK/get2" "$WORK/get3"
head -c 320000 /dev/urandom >"$WORK/hello.bin"
"$BIN" manifest -piece-size 65536 -o "$WORK/hello.manifest.json" "$WORK/hello.bin"

echo "== part 1: seed -until-ratio 1 stops itself after one download =="
(cd "$WORK" && exec "$BIN" seed -addr "127.0.0.1:$SEED_PORT" -until-ratio 1 \
  hello.manifest.json hello.bin) >"$WORK/seed.log" 2>&1 &
SEED_PID=$!
PIDS+=($SEED_PID)
wait_log "$WORK/seed.log" "until ratio 1.00" "seeder never started"
(cd "$WORK/get" && "$BIN" get -peer "127.0.0.1:$SEED_PORT" -no-pex \
  -o "$WORK/hello-copy.bin" "$WORK/hello.manifest.json") | tee "$WORK/get.log"
cmp "$WORK/hello.bin" "$WORK/hello-copy.bin"
echo "download byte-identical"
wait_exit "$SEED_PID" "ratio seeder" "$WORK/seed.log"
grep -q "seed goal reached (ratio)" "$WORK/seed.log" || {
  echo "seeder did not stop on its ratio goal; log:" >&2
  cat "$WORK/seed.log" >&2
  exit 1
}
cat "$WORK/seed.log"
echo "seeder stopped itself at ratio 1"

echo "== part 2: get -seed-after serves the next leecher, then stops =="
(cd "$WORK" && exec "$BIN" seed -addr "127.0.0.1:$SEED_PORT" \
  hello.manifest.json hello.bin) >"$WORK/seed2.log" 2>&1 &
PIDS+=($!)
wait_log "$WORK/seed2.log" "seeding" "second seeder never started"
(cd "$WORK/get2" && exec "$BIN" get -peer "127.0.0.1:$SEED_PORT" -no-pex \
  -seed-after -until-ratio 0.5 -listen "127.0.0.1:$AFTER_PORT" \
  -o "$WORK/hello-copy2.bin" "$WORK/hello.manifest.json") >"$WORK/get2.log" 2>&1 &
AFTER_PID=$!
PIDS+=($AFTER_PID)
wait_log "$WORK/get2.log" "seeding hello.bin" "seed-after leecher never started seeding"
cmp "$WORK/hello.bin" "$WORK/hello-copy2.bin"
echo "first download byte-identical; it is now seeding"
(cd "$WORK/get3" && "$BIN" get -peer "127.0.0.1:$AFTER_PORT" -no-pex \
  -o "$WORK/hello-copy3.bin" "$WORK/hello.manifest.json") | tee "$WORK/get3.log"
cmp "$WORK/hello.bin" "$WORK/hello-copy3.bin"
echo "second download (from the seed-after leecher alone) byte-identical"
wait_exit "$AFTER_PID" "seed-after leecher" "$WORK/get2.log"
grep -q "seed goal reached (ratio)" "$WORK/get2.log" || {
  echo "seed-after leecher did not stop on its ratio goal; log:" >&2
  cat "$WORK/get2.log" >&2
  exit 1
}
cat "$WORK/get2.log"
echo "seed-after leecher stopped itself after its goal"
echo "demo ok"
