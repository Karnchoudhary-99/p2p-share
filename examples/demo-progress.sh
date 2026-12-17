#!/usr/bin/env bash
# End-to-end download-progress demo.
#
# A leecher capped at 64 KiB/s downloads 300000 bytes slowly
# enough to watch the progress line move: pieces, byte percent,
# exact bytes, smoothed speed and ETA on one throttled line.
# The same download with -quiet then prints no progress line at
# all — only the opening line and the final summary, as a script
# would want. Both copies are verified byte-identical.
# Everything runs in a temp dir; nothing is left behind.
set -euo pipefail

cd "$(dirname "$0")/.."
WORK="$(mktemp -d)"
SEED_PORT="${SEED_PORT:-16896}"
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

echo "== starting seeder on 127.0.0.1:$SEED_PORT =="
mkdir -p "$WORK/seed" "$WORK/get" "$WORK/get-quiet"
(cd "$WORK/seed" && exec "$BIN" seed -addr "127.0.0.1:$SEED_PORT" \
  "$WORK/original.manifest.json" "$WORK/original.bin") >"$WORK/seed.log" 2>&1 &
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

echo "== downloading at 64 KiB/s cap, watching progress =="
(cd "$WORK/get" && "$BIN" get -peer "127.0.0.1:$SEED_PORT" \
  -max-download 64KiB \
  -o "$WORK/downloaded.bin" "$WORK/original.manifest.json") \
  >"$WORK/get.log" 2>&1
# Progress redraws are carriage-return separated; split them into
# lines and show the first, a middle one and the final line.
tr '\r' '\n' <"$WORK/get.log" | grep "pieces (" >"$WORK/progress.txt"
echo "progress lines printed: $(wc -l <"$WORK/progress.txt")"
head -n 1 "$WORK/progress.txt"
sed -n '5p' "$WORK/progress.txt"
tail -n 1 "$WORK/progress.txt"
grep -Eq '^[0-9]+/[0-9]+ pieces \([0-9]+\.[0-9]%, .+/.+\) .+/s ETA .+$' "$WORK/progress.txt"
grep -q "100.0%" "$WORK/progress.txt"
# More than the first+final pair: the line really moved.
test "$(wc -l <"$WORK/progress.txt")" -ge 3
cmp "$WORK/original.bin" "$WORK/downloaded.bin"
echo "progress download byte-identical"

echo "== downloading again with -quiet =="
(cd "$WORK/get-quiet" && "$BIN" get -quiet -peer "127.0.0.1:$SEED_PORT" \
  -o "$WORK/downloaded-quiet.bin" "$WORK/original.manifest.json") \
  >"$WORK/get-quiet.log" 2>&1
cat "$WORK/get-quiet.log"
if grep -q "pieces (" "$WORK/get-quiet.log"; then
  echo "-quiet still printed a progress line" >&2
  exit 1
fi
grep -q "transferred:" "$WORK/get-quiet.log"
cmp "$WORK/original.bin" "$WORK/downloaded-quiet.bin"
echo "demo ok: progress line live, -quiet silent, both byte-identical"
