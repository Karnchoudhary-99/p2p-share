#!/usr/bin/env bash
# End-to-end safe-output demo.
#
# A download aimed at a path that already holds different content
# is refused before anything is fetched, and the existing file is
# left byte-for-byte intact. The same download with -force
# replaces it explicitly, and re-running over the now-identical
# output needs no -force at all. Everything runs in a temp dir;
# nothing is left behind.
set -euo pipefail

cd "$(dirname "$0")/.."
WORK="$(mktemp -d)"
SEED_PORT="${SEED_PORT:-16897}"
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

echo "== creating a file, its manifest, and a seeder =="
head -c 200000 /dev/urandom >"$WORK/original.bin"
"$BIN" manifest -piece-size 16384 -o "$WORK/original.manifest.json" "$WORK/original.bin"
mkdir -p "$WORK/seed" "$WORK/get"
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

echo "== an older copy already sits at the output path =="
printf 'an older copy the user still wants\n' >"$WORK/downloaded.bin"
cp "$WORK/downloaded.bin" "$WORK/sentinel.bin"

echo "== get without -force is refused, output untouched =="
if (cd "$WORK/get" && "$BIN" get -peer "127.0.0.1:$SEED_PORT" \
  -o "$WORK/downloaded.bin" "$WORK/original.manifest.json") \
  >"$WORK/refused.log" 2>&1; then
  echo "get overwrote differing output without -force" >&2
  cat "$WORK/refused.log" >&2
  exit 1
fi
cat "$WORK/refused.log"
grep -q "refusing to overwrite" "$WORK/refused.log"
cmp "$WORK/sentinel.bin" "$WORK/downloaded.bin"
echo "existing output intact after refusal"

echo "== get -force replaces it explicitly =="
(cd "$WORK/get" && "$BIN" get -force -peer "127.0.0.1:$SEED_PORT" \
  -o "$WORK/downloaded.bin" "$WORK/original.manifest.json") \
  >"$WORK/forced.log" 2>&1
cat "$WORK/forced.log"
grep -q -- "-force: replacing" "$WORK/forced.log"
cmp "$WORK/original.bin" "$WORK/downloaded.bin"
echo "forced download byte-identical"

echo "== re-running over identical output needs no -force =="
(cd "$WORK/get" && "$BIN" get -peer "127.0.0.1:$SEED_PORT" \
  -o "$WORK/downloaded.bin" "$WORK/original.manifest.json") \
  >"$WORK/rerun.log" 2>&1
cat "$WORK/rerun.log"
cmp "$WORK/original.bin" "$WORK/downloaded.bin"
echo "demo ok: refusal preserved the old copy, -force replaced it, identical re-run clean"
