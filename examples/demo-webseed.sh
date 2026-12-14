#!/usr/bin/env bash
# End-to-end web-seed demo: download with no peers at all.
#
# Builds p2p-share, puts a file on a plain static HTTP server
# (python3 -u -m http.server — which ignores Range requests, so this
# also exercises the full-stream fallback), and downloads it with
# only -webseed: no seeder, no tracker, no DHT. Then it mints a
# magnet link carrying the seed as a ws hint and shows the hint
# riding along. Everything runs in a temp dir; nothing is left
# behind.
set -euo pipefail

cd "$(dirname "$0")/.."
WORK="$(mktemp -d)"
HTTP_PORT="${HTTP_PORT:-18089}"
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

echo "== creating a file and its manifest =="
mkdir -p "$WORK/www" "$WORK/get"
head -c 300000 /dev/urandom >"$WORK/www/hello.bin"
"$BIN" manifest -piece-size 16384 -o "$WORK/hello.manifest.json" "$WORK/www/hello.bin"

echo "== serving the file over plain HTTP on 127.0.0.1:$HTTP_PORT =="
(cd "$WORK/www" && exec python3 -u -m http.server "$HTTP_PORT" --bind 127.0.0.1) \
  >"$WORK/http.log" 2>&1 &
PIDS+=($!)
for _ in $(seq 1 50); do
  grep -q "Serving HTTP" "$WORK/http.log" && break
  sleep 0.2
done
grep -q "Serving HTTP" "$WORK/http.log" || {
  echo "http server never started; log:" >&2
  cat "$WORK/http.log" >&2
  exit 1
}

echo "== downloading from the web seed alone (no peers) =="
(cd "$WORK/get" && "$BIN" get -webseed "http://127.0.0.1:$HTTP_PORT/hello.bin" \
  -o "$WORK/hello-copy.bin" "$WORK/hello.manifest.json")
cmp "$WORK/www/hello.bin" "$WORK/hello-copy.bin"
echo "download byte-identical"

echo "== magnet link carrying the seed as a ws hint =="
LINK="$("$BIN" magnet -webseed "http://127.0.0.1:$HTTP_PORT/hello.bin" \
  "$WORK/hello.manifest.json")"
echo "$LINK"
case "$LINK" in
  *ws=*) ;;
  *) echo "link carries no ws hint" >&2; exit 1 ;;
esac

echo "demo ok: web-seed-only download verified byte-identical"
