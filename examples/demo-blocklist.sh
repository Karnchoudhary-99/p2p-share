#!/usr/bin/env bash
# End-to-end IP blocklist demo.
#
# A seeder blocklisting all of loopback refuses the leecher before
# the handshake. The same seeder with an allow exception for
# 127.0.0.1 inside that blocked network serves it — but a leecher
# whose own blocklist covers the seeder still refuses to dial, and
# says so. Finally the unblocked leecher downloads byte-identical.
# Everything runs in a temp dir; nothing is left behind.
set -euo pipefail

cd "$(dirname "$0")/.."
WORK="$(mktemp -d)"
SEED_PORT="${SEED_PORT:-16893}"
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

echo "== creating a file, its manifest, and two blocklists =="
mkdir -p "$WORK/get"
head -c 320000 /dev/urandom >"$WORK/hello.bin"
"$BIN" manifest -piece-size 65536 -o "$WORK/hello.manifest.json" "$WORK/hello.bin"
printf '127.0.0.0/8\n' >"$WORK/block-all-loopback.txt"
printf '127.0.0.0/8\n!127.0.0.1\n' >"$WORK/block-with-exception.txt"

echo "== seeding with all of loopback blocklisted =="
(cd "$WORK" && exec "$BIN" seed -addr "127.0.0.1:$SEED_PORT" \
  -blocklist "$WORK/block-all-loopback.txt" -seed-time 6s \
  hello.manifest.json hello.bin) >"$WORK/seed1.log" 2>&1 &
SEED1_PID=$!
PIDS+=($SEED1_PID)
wait_for "$WORK/seed1.log" "blocklist: 1 blocked entry" "blocklist banner"
wait_for "$WORK/seed1.log" "seeding " "seeder start"

echo "== the leecher is refused before the handshake =="
if (cd "$WORK/get" && "$BIN" get -peer "127.0.0.1:$SEED_PORT" -no-pex \
    -o "$WORK/hello-copy.bin" "$WORK/hello.manifest.json") >"$WORK/get-refused.log" 2>&1; then
  echo "leecher downloaded from a seeder that blocklists it:" >&2
  cat "$WORK/get-refused.log" >&2
  exit 1
fi
echo "leecher refused, as the seeder's blocklist requires"
wait "$SEED1_PID"
grep -q "blocklist refused 1 inbound and 0 outbound" "$WORK/seed1.log" || {
  echo "inbound refusal not reported in seed log:" >&2
  cat "$WORK/seed1.log" >&2
  exit 1
}
grep "blocklist refused" "$WORK/seed1.log"

echo "== seeding again, with an allow exception for 127.0.0.1 =="
(cd "$WORK" && exec "$BIN" seed -addr "127.0.0.1:$SEED_PORT" \
  -blocklist "$WORK/block-with-exception.txt" -seed-time 12s \
  hello.manifest.json hello.bin) >"$WORK/seed2.log" 2>&1 &
SEED2_PID=$!
PIDS+=($SEED2_PID)
wait_for "$WORK/seed2.log" "1 allow exception" "exception banner"
wait_for "$WORK/seed2.log" "seeding " "seeder restart"

echo "== a leecher blocklisting the seeder refuses to dial it =="
if (cd "$WORK/get" && "$BIN" get -peer "127.0.0.1:$SEED_PORT" -no-pex \
    -blocklist "$WORK/block-all-loopback.txt" \
    -o "$WORK/hello-copy.bin" "$WORK/hello.manifest.json") >"$WORK/get-blocked.log" 2>&1; then
  echo "leecher downloaded from a peer its own blocklist covers:" >&2
  cat "$WORK/get-blocked.log" >&2
  exit 1
fi
grep -q "blocklist refused 0 inbound and 1 outbound" "$WORK/get-blocked.log" || {
  echo "outbound refusal not reported in get log:" >&2
  cat "$WORK/get-blocked.log" >&2
  exit 1
}
grep "blocklist refused" "$WORK/get-blocked.log"

echo "== the unblocked leecher downloads through the exception =="
(cd "$WORK/get" && "$BIN" get -peer "127.0.0.1:$SEED_PORT" -no-pex \
  -o "$WORK/hello-copy.bin" "$WORK/hello.manifest.json") | tee "$WORK/get.log"
cmp "$WORK/hello.bin" "$WORK/hello-copy.bin"
echo "download byte-identical through the allow exception"
wait "$SEED2_PID"
