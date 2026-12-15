#!/usr/bin/env bash
# Known-nodes demo: rejoin the DHT with no bootstrap address.
#
# First run joins through a bootstrap node and saves every DHT
# node it met to a known-nodes file (-dht-known). The second
# download is given only that file — no -dht, no -peer, no
# -tracker — and still finds the seeder, because the saved
# contacts are pinged and the lookup walks from there.
# Everything runs in a temp dir; nothing is left behind.
set -euo pipefail

cd "$(dirname "$0")/.."
WORK="$(mktemp -d)"
DHT_PORT="${DHT_PORT:-16892}"
SEED_PORT="${SEED_PORT:-16895}"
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
"$BIN" dht -addr "127.0.0.1:$DHT_PORT" -known "$WORK/dht-known.json" \
  >"$WORK/dht.log" 2>&1 &
PIDS+=($!)
wait_for "$WORK/dht.log" "dht node"

echo "== seeding, announcing through the DHT, saving known nodes =="
mkdir -p "$WORK/seed" "$WORK/get" "$WORK/get-again"
(cd "$WORK/seed" && exec "$BIN" seed -addr "127.0.0.1:$SEED_PORT" \
  -dht "127.0.0.1:$DHT_PORT" -dht-known "$WORK/seed-known.json" \
  "$WORK/hello.manifest.json" "$WORK/hello.bin") >"$WORK/seed.log" 2>&1 &
PIDS+=($!)
wait_for "$WORK/seed.log" "announced to DHT"
grep "announced to DHT" "$WORK/seed.log"

echo "== first download: bootstrap address + save known nodes =="
(cd "$WORK/get" && "$BIN" get -dht "127.0.0.1:$DHT_PORT" \
  -dht-known "$WORK/get-known.json" \
  -o "$WORK/hello-copy.bin" "$WORK/hello.manifest.json")
cmp "$WORK/hello.bin" "$WORK/hello-copy.bin"
echo "download byte-identical"
echo "known-nodes file:"
cat "$WORK/get-known.json"

echo "== second download: known-nodes file only, no bootstrap =="
(cd "$WORK/get-again" && "$BIN" get -dht-known "$WORK/get-known.json" \
  -o "$WORK/hello-again.bin" "$WORK/hello.manifest.json")
cmp "$WORK/hello.bin" "$WORK/hello-again.bin"
echo "second download byte-identical"

echo "demo ok: DHT rejoin through known nodes verified"
