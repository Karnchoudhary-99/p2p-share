#!/usr/bin/env bash
# End-to-end bandwidth-cap demo: a polite seeder.
#
# Builds p2p-share, seeds a 300000-byte file with -max-upload 100KB,
# and downloads it. The burst allowance (one second of rate) covers
# the first 100000 bytes; the remaining 200000 pace out over about
# two seconds, so the download must visibly take its time — the
# script asserts at least 1.5s elapsed and a byte-identical copy.
# Everything runs in a temp dir; nothing is left behind.
set -euo pipefail

cd "$(dirname "$0")/.."
WORK="$(mktemp -d)"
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

echo "== creating a file and its manifest =="
mkdir -p "$WORK/get"
head -c 300000 /dev/urandom >"$WORK/hello.bin"
"$BIN" manifest -piece-size 16384 -o "$WORK/hello.manifest.json" "$WORK/hello.bin"

echo "== seeding with -max-upload 100KB on 127.0.0.1:$SEED_PORT =="
(cd "$WORK" && exec "$BIN" seed -addr "127.0.0.1:$SEED_PORT" \
  -max-upload 100KB hello.manifest.json hello.bin) >"$WORK/seed.log" 2>&1 &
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
grep "bandwidth caps" "$WORK/seed.log"

echo "== downloading (must pace: ~2s, not instant) =="
START_NS="$(date +%s%N)"
(cd "$WORK/get" && "$BIN" get -peer "127.0.0.1:$SEED_PORT" \
  -o "$WORK/hello-copy.bin" "$WORK/hello.manifest.json")
END_NS="$(date +%s%N)"
ELAPSED_MS=$(( (END_NS - START_NS) / 1000000 ))
echo "download took ${ELAPSED_MS}ms"
if [ "$ELAPSED_MS" -lt 1500 ]; then
  echo "download finished in ${ELAPSED_MS}ms; upload cap did not pace it" >&2
  exit 1
fi
cmp "$WORK/hello.bin" "$WORK/hello-copy.bin"
echo "download byte-identical"

echo "demo ok: capped seeder paced the download, copy verified"
