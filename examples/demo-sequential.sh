#!/usr/bin/env bash
# End-to-end sequential-download demo.
#
# Builds p2p-share, seeds a 320000-byte file as 64 KiB pieces, and
# downloads it with -sequential: the output must name the sequential
# order and the copy must be byte-identical. A second, plain download
# must name the rarest-first default instead. Everything runs in a
# temp dir; nothing is left behind.
set -euo pipefail

cd "$(dirname "$0")/.."
WORK="$(mktemp -d)"
SEED_PORT="${SEED_PORT:-16887}"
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

echo "== creating a file and its manifest (64 KiB pieces) =="
mkdir -p "$WORK/get" "$WORK/get2"
head -c 320000 /dev/urandom >"$WORK/hello.bin"
"$BIN" manifest -piece-size 65536 -o "$WORK/hello.manifest.json" "$WORK/hello.bin"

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

echo "== downloading sequentially (lowest piece first) =="
(cd "$WORK/get" && "$BIN" get -peer "127.0.0.1:$SEED_PORT" \
  -sequential -o "$WORK/hello-copy.bin" \
  "$WORK/hello.manifest.json") | tee "$WORK/get.log"
grep -q "sequential order" "$WORK/get.log" || {
  echo "expected sequential order in output; log:" >&2
  cat "$WORK/get.log" >&2
  exit 1
}
cmp "$WORK/hello.bin" "$WORK/hello-copy.bin"
echo "sequential download byte-identical"

echo "== downloading with the rarest-first default =="
(cd "$WORK/get2" && "$BIN" get -peer "127.0.0.1:$SEED_PORT" \
  -o "$WORK/hello-copy2.bin" \
  "$WORK/hello.manifest.json") | tee "$WORK/get2.log"
grep -q "rarest-first order" "$WORK/get2.log" || {
  echo "expected rarest-first order in output; log:" >&2
  cat "$WORK/get2.log" >&2
  exit 1
}
cmp "$WORK/hello.bin" "$WORK/hello-copy2.bin"
echo "rarest-first download byte-identical"
