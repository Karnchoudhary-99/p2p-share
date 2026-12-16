#!/usr/bin/env bash
# End-to-end inbound connection limits demo.
#
# The seeder allows exactly one inbound connection. A silent
# socket — connects, says nothing, the cheapest flood there is —
# takes that slot, so a real leecher is refused unhandshaken.
# Once the silent socket goes away the slot frees, the same
# leecher downloads byte-identical, and the seeder's summary
# reports the refusal. Everything runs in a temp dir; nothing is
# left behind.
set -euo pipefail

cd "$(dirname "$0")/.."
WORK="$(mktemp -d)"
SEED_PORT="${SEED_PORT:-16892}"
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

echo "== creating a file and its manifest (64 KiB pieces) =="
mkdir -p "$WORK/get"
head -c 320000 /dev/urandom >"$WORK/hello.bin"
"$BIN" manifest -piece-size 65536 -o "$WORK/hello.manifest.json" "$WORK/hello.bin"

echo "== seeding with room for exactly one inbound connection =="
(cd "$WORK" && exec "$BIN" seed -addr "127.0.0.1:$SEED_PORT" \
  -max-inbound 1 -max-inbound-per-ip -1 -seed-time 12s \
  hello.manifest.json hello.bin) >"$WORK/seed.log" 2>&1 &
SEED_PID=$!
PIDS+=($SEED_PID)
wait_for "$WORK/seed.log" "inbound connection limits: 1 total, unlimited per IP" "limits banner"
wait_for "$WORK/seed.log" "seeding " "seeder start"

echo "== a silent socket takes the only slot =="
python3 - "$SEED_PORT" "$WORK/holder-ready" <<'PY' &
import socket, sys, time
s = socket.create_connection(("127.0.0.1", int(sys.argv[1])))
s.recv(64)  # the seeder's handshake; we never answer it
open(sys.argv[2], "w").write("ready")
time.sleep(5)
s.close()
PY
PIDS+=($!)
for _ in $(seq 1 50); do
  [ -f "$WORK/holder-ready" ] && break
  sleep 0.2
done
[ -f "$WORK/holder-ready" ] || { echo "silent socket never connected" >&2; exit 1; }

echo "== the real leecher is refused while the slot is taken =="
if (cd "$WORK/get" && "$BIN" get -peer "127.0.0.1:$SEED_PORT" -no-pex \
    -o "$WORK/hello-copy.bin" "$WORK/hello.manifest.json") >"$WORK/get-refused.log" 2>&1; then
  echo "leecher downloaded despite -max-inbound 1 being occupied:" >&2
  cat "$WORK/get-refused.log" >&2
  exit 1
fi
echo "leecher refused unhandshaken, as the cap requires"

echo "== silent socket leaves; the same leecher now downloads =="
sleep 6
(cd "$WORK/get" && "$BIN" get -peer "127.0.0.1:$SEED_PORT" -no-pex \
  -o "$WORK/hello-copy.bin" "$WORK/hello.manifest.json") | tee "$WORK/get.log"
cmp "$WORK/hello.bin" "$WORK/hello-copy.bin"
echo "download byte-identical once the slot freed"

echo "== seeder summary reports the refusal =="
wait "$SEED_PID"
grep -q "inbound limits refused 1 connection(s)" "$WORK/seed.log" || {
  echo "refusal not reported in seed log:" >&2
  cat "$WORK/seed.log" >&2
  exit 1
}
grep "inbound limits refused" "$WORK/seed.log"
