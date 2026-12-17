#!/usr/bin/env bash
# End-to-end peer-ban demo.
#
# A fake peer (python3, speaking just enough of the wire
# protocol) claims every piece and answers requests with
# corrupt bytes. A leecher that asks only it fails — but bans
# it, and says so. The same leecher then downloads
# byte-identical from an honest seeder. Finally a seeder told
# to connect to the corrupt peer bans it and stops retrying
# instead of logging a refusal every few seconds.
# Everything runs in a temp dir; nothing is left behind.
set -euo pipefail

cd "$(dirname "$0")/.."
WORK="$(mktemp -d)"
SEED_PORT="${SEED_PORT:-16894}"
CORRUPT_PORT="${CORRUPT_PORT:-16895}"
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

echo "== creating a file and its manifest =="
mkdir -p "$WORK/get" "$WORK/get2"
head -c 320000 /dev/urandom >"$WORK/hello.bin"
"$BIN" manifest -piece-size 65536 -o "$WORK/hello.manifest.json" "$WORK/hello.bin"

echo "== starting the corrupt peer on 127.0.0.1:$CORRUPT_PORT =="
python3 - "$CORRUPT_PORT" "$WORK/hello.manifest.json" "$WORK/corrupt-ready" <<'PY' &
import json, socket, struct, sys

port, manifest_path, ready_path = int(sys.argv[1]), sys.argv[2], sys.argv[3]
manifest = json.load(open(manifest_path))
root = bytes.fromhex(manifest["root_hash"])
pieces = manifest["pieces"]

def send_msg(conn, mtype, payload=b""):
    conn.sendall(struct.pack(">I", 1 + len(payload)) + bytes([mtype]) + payload)

def recv_exact(conn, n):
    buf = b""
    while len(buf) < n:
        chunk = conn.recv(n - len(buf))
        if not chunk:
            raise ConnectionError("peer went away")
        buf += chunk
    return buf

srv = socket.socket()
srv.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
srv.bind(("127.0.0.1", port))
srv.listen(5)
open(ready_path, "w").write("ready\n")
while True:
    conn, _ = srv.accept()
    try:
        # Handshake: [len][name][8 reserved][32 root][20 peer id].
        # Reserved stays zero: no block capability, whole pieces.
        name = b"p2p-share/1"
        conn.sendall(bytes([len(name)]) + name + b"\x00" * 8 + root + b"-PS0001-corruptpeer!")
        theirs = recv_exact(conn, 1)
        recv_exact(conn, theirs[0] + 8 + 32 + 20)
        # Claim every piece, unchoke, and push one corrupt piece
        # unsolicited — proof on arrival.
        # Spare bits past the last piece must stay zero; the
        # protocol rejects a bitfield that sets them.
        bits = bytearray((len(pieces) + 7) // 8)
        for i in range(len(pieces)):
            bits[i // 8] |= 1 << (7 - i % 8)
        bitfield = bytes(bits)
        send_msg(conn, 5, bitfield)
        send_msg(conn, 1)
        send_msg(conn, 7, struct.pack(">I", 0) + b"\xee" * pieces[0]["length"])
        while True:
            (length,) = struct.unpack(">I", recv_exact(conn, 4))
            if length == 0:
                continue
            body = recv_exact(conn, length)
            if body[0] == 6:  # request: answer corrupt, right length
                (index,) = struct.unpack(">I", body[1:5])
                send_msg(conn, 7, struct.pack(">I", index) + b"\xee" * pieces[index]["length"])
    except (ConnectionError, BrokenPipeError, ConnectionResetError):
        pass
    finally:
        conn.close()
PY
PIDS+=($!)
for _ in $(seq 1 50); do
  [ -f "$WORK/corrupt-ready" ] && break
  sleep 0.2
done
[ -f "$WORK/corrupt-ready" ] || { echo "corrupt peer never started" >&2; exit 1; }

echo "== a leecher asking only the corrupt peer fails, and bans it =="
if (cd "$WORK/get" && "$BIN" get -peer "127.0.0.1:$CORRUPT_PORT" -no-pex \
    -o "$WORK/hello-copy.bin" "$WORK/hello.manifest.json") >"$WORK/get-corrupt.log" 2>&1; then
  echo "leecher downloaded from the corrupt peer:" >&2
  cat "$WORK/get-corrupt.log" >&2
  exit 1
fi
grep -q "peer bans: 1 corrupt sender(s) banned" "$WORK/get-corrupt.log" || {
  echo "ban not reported in get log:" >&2
  cat "$WORK/get-corrupt.log" >&2
  exit 1
}
grep "peer bans" "$WORK/get-corrupt.log"

echo "== seeding honestly, and downloading byte-identical =="
(cd "$WORK" && exec "$BIN" seed -addr "127.0.0.1:$SEED_PORT" \
  -seed-time 10s hello.manifest.json hello.bin) >"$WORK/seed.log" 2>&1 &
SEED_PID=$!
PIDS+=($SEED_PID)
wait_for "$WORK/seed.log" "seeding " "seeder start"
(cd "$WORK/get2" && "$BIN" get -peer "127.0.0.1:$SEED_PORT" -no-pex \
  -o "$WORK/hello-copy.bin" "$WORK/hello.manifest.json") | tee "$WORK/get.log"
cmp "$WORK/hello.bin" "$WORK/hello-copy.bin"
echo "download byte-identical from the honest seeder"
wait "$SEED_PID"

echo "== a seeder told to connect to the corrupt peer bans it and stops retrying =="
(cd "$WORK" && exec "$BIN" seed -addr "127.0.0.1:$SEED_PORT" \
  -peer "127.0.0.1:$CORRUPT_PORT" -no-pex -seed-time 4s \
  -dir "$WORK/seed2-pieces" hello.manifest.json hello.bin) >"$WORK/seed2.log" 2>&1 &
SEED2_PID=$!
PIDS+=($SEED2_PID)
wait_for "$WORK/seed2.log" "is banned for sending corrupt data; not connecting" "ban-and-stop"
wait "$SEED2_PID"
grep -q "peer bans: 1 corrupt sender(s) banned" "$WORK/seed2.log" || {
  echo "ban not reported in seed log:" >&2
  cat "$WORK/seed2.log" >&2
  exit 1
}
grep "banned" "$WORK/seed2.log"
echo "peer-ban demo OK"
