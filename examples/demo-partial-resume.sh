#!/usr/bin/env bash
# End-to-end partial-resume demo.
#
# Builds p2p-share, seeds a 300000-byte file (64 KiB pieces), and
# starts a download capped at 32KiB/s so it is still mid-piece
# after two seconds (the burst allowance is one piece).
# The leecher is killed (the Ctrl-C case); the blocks it already
# received must be persisted as a .partial file in its piece store.
# A second get then resumes mid-piece, reports the reused blocks,
# and produces a byte-identical copy with no partial files left.
# Everything runs in a temp dir; nothing is left behind.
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
mkdir -p "$WORK/get"
head -c 300000 /dev/urandom >"$WORK/hello.bin"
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

echo "== downloading at 32KiB/s, killed mid-piece after 2s =="
(cd "$WORK/get" && exec "$BIN" get -peer "127.0.0.1:$SEED_PORT" \
  -block-size 16KiB -max-download 32KiB -o "$WORK/hello-copy.bin" \
  "$WORK/hello.manifest.json") >"$WORK/get1.log" 2>&1 &
GET_PID=$!
sleep 2
kill "$GET_PID" 2>/dev/null || true
wait "$GET_PID" 2>/dev/null || true
PARTIALS="$(find "$WORK/get/.p2p-share" -name '*.partial' | wc -l)"
if [ "$PARTIALS" -lt 1 ]; then
  echo "no partial file persisted after the kill; log:" >&2
  cat "$WORK/get1.log" >&2
  exit 1
fi
echo "persisted partial file(s): $PARTIALS"

echo "== resuming at full speed =="
(cd "$WORK/get" && "$BIN" get -peer "127.0.0.1:$SEED_PORT" \
  -block-size 16KiB -o "$WORK/hello-copy.bin" \
  "$WORK/hello.manifest.json") | tee "$WORK/get2.log"
grep -q "partial resume: .* block(s) reused" "$WORK/get2.log" || {
  echo "resume did not report reused blocks; log:" >&2
  cat "$WORK/get2.log" >&2
  exit 1
}
cmp "$WORK/hello.bin" "$WORK/hello-copy.bin"
echo "resumed download byte-identical"
PARTIALS="$(find "$WORK/get/.p2p-share" -name '*.partial' | wc -l)"
if [ "$PARTIALS" -ne 0 ]; then
  echo "partial files left after completion: $PARTIALS" >&2
  exit 1
fi
echo "no partial files left"
