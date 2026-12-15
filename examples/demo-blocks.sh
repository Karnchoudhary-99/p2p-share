#!/usr/bin/env bash
# End-to-end block-request demo.
#
# Builds p2p-share, seeds a 300000-byte file as 256 KiB pieces, and
# downloads it in 16 KiB blocks: 16 blocks for the full piece and 3
# for the short tail, 19 in total. The script asserts the reported
# block count and a byte-identical copy, then repeats the download
# with -no-blocks and asserts no blocks are reported. Everything
# runs in a temp dir; nothing is left behind.
set -euo pipefail

cd "$(dirname "$0")/.."
WORK="$(mktemp -d)"
SEED_PORT="${SEED_PORT:-16886}"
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

echo "== creating a file and its manifest (256 KiB pieces) =="
mkdir -p "$WORK/get" "$WORK/get2"
head -c 300000 /dev/urandom >"$WORK/hello.bin"
"$BIN" manifest -piece-size 262144 -o "$WORK/hello.manifest.json" "$WORK/hello.bin"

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

echo "== downloading in 16 KiB blocks =="
(cd "$WORK/get" && "$BIN" get -peer "127.0.0.1:$SEED_PORT" \
  -block-size 16KiB -o "$WORK/hello-copy.bin" \
  "$WORK/hello.manifest.json") | tee "$WORK/get.log"
grep -q "blocks: 19 received" "$WORK/get.log" || {
  echo "expected 19 blocks received; log:" >&2
  cat "$WORK/get.log" >&2
  exit 1
}
cmp "$WORK/hello.bin" "$WORK/hello-copy.bin"
echo "block download byte-identical"

echo "== downloading whole-piece with -no-blocks =="
(cd "$WORK/get2" && "$BIN" get -peer "127.0.0.1:$SEED_PORT" \
  -no-blocks -o "$WORK/hello-copy2.bin" \
  "$WORK/hello.manifest.json") | tee "$WORK/get2.log"
if grep -q "blocks:" "$WORK/get2.log"; then
  echo "-no-blocks download reported blocks; log:" >&2
  cat "$WORK/get2.log" >&2
  exit 1
fi
cmp "$WORK/hello.bin" "$WORK/hello-copy2.bin"
echo "whole-piece download byte-identical"
