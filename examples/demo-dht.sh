#!/usr/bin/env bash
# End-to-end trackerless demo: discovery through the DHT alone.
#
# Builds p2p-share, starts a standalone DHT bootstrap node, seeds
# a file announcing through it, and downloads in a clean directory
# that is given only the bootstrap address and the manifest — no
# -peer, no -tracker. Then repeats the download from a bare
# magnet link, so even the manifest is found through the DHT.
# Everything runs in a temp dir; nothing is left behind.
set -euo pipefail

cd "$(dirname "$0")/.."
WORK="$(mktemp -d)"
DHT_PORT="${DHT_PORT:-16882}"
SEED_PORT="${SEED_PORT:-16885}"
PIDS=()
cleanup() {
  for pid in "${PIDS[@]:-}"; do
    kill "$pid" 2>/dev/null || true
  done
  rm -rf "$WORK"
}
trap cleanup EXIT

wait_for() { # logfile pattern
  for _ in $(seq 1 50); do
    grep -q "$2" "$1" && return 0
    sleep 0.2
  done
  echo "never saw '$2' in $1:" >&2
  cat "$1" >&2
  exit 1
}

echo "== building =="
go build -o "$WORK/p2p-share" ./cmd/p2p-share
BIN="$WORK/p2p-share"

echo "== creating a file and its manifest =="
head -c 300000 /dev/urandom >"$WORK/hello.bin"
"$BIN" manifest -piece-size 16384 -o "$WORK/hello.manifest.json" "$WORK/hello.bin"

echo "== starting DHT bootstrap node on 127.0.0.1:$DHT_PORT (udp) =="
"$BIN" dht -addr "127.0.0.1:$DHT_PORT" >"$WORK/dht.log" 2>&1 &
PIDS+=($!)
wait_for "$WORK/dht.log" "dht node"

echo "== seeding, announcing through the DHT only =="
mkdir -p "$WORK/seed" "$WORK/get" "$WORK/get-magnet"
(cd "$WORK/seed" && exec "$BIN" seed -addr "127.0.0.1:$SEED_PORT" \
  -dht "127.0.0.1:$DHT_PORT" \
  "$WORK/hello.manifest.json" "$WORK/hello.bin") >"$WORK/seed.log" 2>&1 &
PIDS+=($!)
wait_for "$WORK/seed.log" "announced to DHT"
grep "announced to DHT" "$WORK/seed.log"

echo "== downloading with only the bootstrap address =="
(cd "$WORK/get" && "$BIN" get -dht "127.0.0.1:$DHT_PORT" \
  -o "$WORK/hello-copy.bin" "$WORK/hello.manifest.json")
cmp "$WORK/hello.bin" "$WORK/hello-copy.bin"
echo "download byte-identical"

echo "== downloading from a bare magnet link via the DHT =="
LINK="$("$BIN" magnet "$WORK/hello.manifest.json")"
echo "$LINK"
(cd "$WORK/get-magnet" && "$BIN" get -dht "127.0.0.1:$DHT_PORT" \
  -o "$WORK/hello-magnet.bin" "$LINK")
cmp "$WORK/hello.bin" "$WORK/hello-magnet.bin"
echo "magnet download byte-identical"

echo "demo ok: trackerless DHT discovery verified (manifest + magnet)"
