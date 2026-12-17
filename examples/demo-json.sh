#!/usr/bin/env bash
# JSON output demo: every reporting command prints exactly one JSON
# document a script can parse — no human text mixed in. The demo
# publishes a signed manifest using only -json output to carry the
# root hash, signer and magnet link between steps, and checks that
# a corrupt file makes verify -json say ok:false AND exit non-zero.
# Everything runs in a temp dir; nothing is left behind.
set -euo pipefail

cd "$(dirname "$0")/.."
WORK="$(mktemp -d)"
trap 'rm -rf "$WORK"' EXIT

echo "== building =="
go build -o "$WORK/p2p-share" ./cmd/p2p-share
BIN="$WORK/p2p-share"

# field <file> <key>: print one top-level JSON field (python3 is
# used instead of jq so the demo needs no extra tools).
field() {
  python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))[sys.argv[2]])' "$1" "$2"
}

echo "== keygen -json: public material only =="
"$BIN" keygen -json -o "$WORK/publisher.key" >"$WORK/keygen.json"
cat "$WORK/keygen.json"
if grep -qF "$(cat "$WORK/publisher.key")" "$WORK/keygen.json"; then
  echo "private key leaked into keygen -json output" >&2
  exit 1
fi
SIGNER="$(field "$WORK/keygen.json" public_key)"

echo "== manifest -json (signed at creation) =="
head -c 200000 /dev/urandom >"$WORK/release.bin"
"$BIN" manifest -json -piece-size 16384 -sign-key "$WORK/publisher.key" \
  -o "$WORK/release.manifest.json" "$WORK/release.bin" >"$WORK/manifest.json"
cat "$WORK/manifest.json"
ROOT="$(field "$WORK/manifest.json" root_hash)"
test "$(field "$WORK/manifest.json" signer)" = "$SIGNER"

echo "== show -json agrees on root and signer =="
"$BIN" show -json "$WORK/release.manifest.json" >"$WORK/show.json"
test "$(field "$WORK/show.json" root_hash)" = "$ROOT"
test "$(field "$WORK/show.json" signed)" = "True"

echo "== magnet -json: hints exactly as embedded =="
"$BIN" magnet -json -tracker http://127.0.0.1:6969 -tracker http://127.0.0.1:6969 \
  -peer 127.0.0.1:6881 "$WORK/release.manifest.json" >"$WORK/magnet.json"
cat "$WORK/magnet.json"
python3 - "$WORK/magnet.json" "$SIGNER" << 'PY'
import json, sys
res = json.load(open(sys.argv[1]))
assert res["trackers"] == ["http://127.0.0.1:6969"], res  # deduped
assert res["peers"] == ["127.0.0.1:6881"], res
assert res["web_seeds"] == [], res
assert res["trusted_key"] == sys.argv[2], res  # signer pinned
assert res["magnet"].startswith("magnet:?"), res
PY

echo "== verify -json: ok, then corrupt -> ok:false + non-zero exit =="
"$BIN" verify -json "$WORK/release.manifest.json" "$WORK/release.bin" >"$WORK/verify.json"
cat "$WORK/verify.json"
test "$(field "$WORK/verify.json" ok)" = "True"
printf 'x' | dd of="$WORK/release.bin" bs=1 seek=10 conv=notrunc status=none
if "$BIN" verify -json "$WORK/release.manifest.json" "$WORK/release.bin" \
    >"$WORK/verify-bad.json" 2>"$WORK/verify-bad.err"; then
  echo "verify accepted a corrupt file" >&2
  exit 1
fi
cat "$WORK/verify-bad.json"
test "$(field "$WORK/verify-bad.json" ok)" = "False"
grep -q '"error"' "$WORK/verify-bad.json"

echo "demo ok: one JSON document per command, root/signer carried between steps, corrupt verify gated by exit code"
