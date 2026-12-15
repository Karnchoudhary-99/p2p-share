#!/usr/bin/env bash
# End-to-end store check/repair demo.
#
# Builds p2p-share, seeds a 300000-byte file (64 KiB pieces) and
# downloads it, then silently corrupts one piece file in the
# leecher's store (same size, wrong bytes — the damage presence
# checks cannot see). `check` must name the corrupt piece and exit
# non-zero; `check -repair` must remove it; a final `get` re-fetches
# just that piece and the copy is byte-identical again.
# Everything runs in a temp dir; nothing is left behind.
set -euo pipefail

cd "$(dirname "$0")/.."
WORK="$(mktemp -d)"
SEED_PORT="${SEED_PORT:-16888}"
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

echo "== seeding on 127.0.0.1:$SEED_PORT and downloading =="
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
(cd "$WORK/get" && "$BIN" get -peer "127.0.0.1:$SEED_PORT" \
  -o "$WORK/hello-copy.bin" "$WORK/hello.manifest.json")
cmp "$WORK/hello.bin" "$WORK/hello-copy.bin"
echo "download byte-identical"

echo "== check on the healthy store =="
(cd "$WORK/get" && "$BIN" check "$WORK/hello.manifest.json") | tee "$WORK/check1.log"
grep -q "ok: store complete and verified" "$WORK/check1.log"

echo "== silently corrupting piece 1 in the leecher store =="
PIECE="$(find "$WORK/get/.p2p-share" -name '000001.piece')"
head -c 65536 /dev/zero >"$PIECE"

echo "== check must fail and name the corrupt piece =="
if (cd "$WORK/get" && "$BIN" check "$WORK/hello.manifest.json") >"$WORK/check2.log" 2>&1; then
  echo "check passed on a corrupt store:" >&2
  cat "$WORK/check2.log" >&2
  exit 1
fi
cat "$WORK/check2.log"
grep -q "corrupt: piece 1 (hash mismatch)" "$WORK/check2.log"

echo "== repair removes it; re-download re-fetches just that piece =="
(cd "$WORK/get" && "$BIN" check -repair "$WORK/hello.manifest.json") | tee "$WORK/check3.log"
grep -q "repair: removed corrupt piece 1" "$WORK/check3.log"
(cd "$WORK/get" && "$BIN" get -peer "127.0.0.1:$SEED_PORT" \
  -o "$WORK/hello-copy2.bin" "$WORK/hello.manifest.json")
cmp "$WORK/hello.bin" "$WORK/hello-copy2.bin"
(cd "$WORK/get" && "$BIN" check "$WORK/hello.manifest.json") | tee "$WORK/check4.log"
grep -q "ok: store complete and verified" "$WORK/check4.log"
echo "store repaired and complete again"
