package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// decodeOne parses out as exactly one JSON document: trailing human
// text mixed into -json output must fail here, not in a user's
// script.
func decodeOne(t *testing.T, out *bytes.Buffer, v any) {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(out.Bytes()))
	if err := dec.Decode(v); err != nil {
		t.Fatalf("output is not JSON: %v\n%s", err, out.String())
	}
	if dec.More() {
		t.Fatalf("output has trailing data after the JSON document:\n%s", out.String())
	}
}

func writeManifest(t *testing.T, dir, name string, data []byte, pieceSize string) string {
	t.Helper()
	src := filepath.Join(dir, name)
	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatal(err)
	}
	man := src + ".manifest.json"
	var out bytes.Buffer
	if err := run([]string{"manifest", "-piece-size", pieceSize, "-o", man, src}, &out); err != nil {
		t.Fatal(err)
	}
	return man
}

func TestShowJSONSingleFile(t *testing.T) {
	dir := t.TempDir()
	man := writeManifest(t, dir, "hello.txt", bytes.Repeat([]byte("hello p2p\n"), 100), "64")
	var out bytes.Buffer
	if err := run([]string{"show", "-json", man}, &out); err != nil {
		t.Fatal(err)
	}
	var sum manifestSummary
	decodeOne(t, &out, &sum)
	if sum.Name != "hello.txt" || sum.Size != 1000 || sum.PieceSize != 64 || sum.Pieces != 16 {
		t.Fatalf("summary %+v", sum)
	}
	if len(sum.RootHash) != 64 || sum.MultiFile || sum.Signed || sum.Signer != "" || len(sum.Files) != 0 {
		t.Fatalf("summary %+v", sum)
	}
	if !strings.HasPrefix(sum.Magnet, "magnet:?") || !strings.Contains(sum.Magnet, sum.RootHash) {
		t.Fatalf("magnet %q", sum.Magnet)
	}
}

func TestShowJSONTreeAndSigned(t *testing.T) {
	dir := t.TempDir()
	tree := filepath.Join(dir, "album")
	os.MkdirAll(filepath.Join(tree, "disc1"), 0o755)
	os.WriteFile(filepath.Join(tree, "disc1", "a.bin"), bytes.Repeat([]byte("a"), 100), 0o644)
	os.WriteFile(filepath.Join(tree, "empty.txt"), nil, 0o644)
	os.WriteFile(filepath.Join(tree, "notes.txt"), bytes.Repeat([]byte("n"), 10), 0o644)
	key := filepath.Join(dir, "pub.key")
	var out bytes.Buffer
	if err := run([]string{"keygen", "-o", key}, &out); err != nil {
		t.Fatal(err)
	}
	man := filepath.Join(dir, "album.manifest.json")
	out.Reset()
	if err := run([]string{"manifest", "-piece-size", "64", "-sign-key", key, "-o", man, tree}, &out); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run([]string{"show", "-json", man}, &out); err != nil {
		t.Fatal(err)
	}
	var sum manifestSummary
	decodeOne(t, &out, &sum)
	if !sum.MultiFile || !sum.Signed || len(sum.Signer) != 64 || sum.Fingerprint == "" {
		t.Fatalf("summary %+v", sum)
	}
	if len(sum.Files) != 3 {
		t.Fatalf("files %+v", sum.Files)
	}
	byPath := map[string]fileSummary{}
	for _, f := range sum.Files {
		byPath[f.Path] = f
	}
	a := byPath["disc1/a.bin"]
	if a.FirstPiece == nil || *a.FirstPiece != 0 || a.LastPiece == nil || *a.LastPiece != 1 {
		t.Fatalf("a.bin range %+v", a)
	}
	if e := byPath["empty.txt"]; e.FirstPiece != nil || e.LastPiece != nil {
		t.Fatalf("empty file must have no piece range: %+v", e)
	}
	// The magnet in the summary pins the signer, like show's does.
	if !strings.Contains(sum.Magnet, "x.pk="+sum.Signer) {
		t.Fatalf("magnet %q does not pin signer", sum.Magnet)
	}
}

func TestVerifyJSON(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("verify me "), 50)
	man := writeManifest(t, dir, "data.bin", data, "64")
	src := filepath.Join(dir, "data.bin")

	var out bytes.Buffer
	if err := run([]string{"verify", "-json", man, src}, &out); err != nil {
		t.Fatal(err)
	}
	var res verifyResult
	decodeOne(t, &out, &res)
	if !res.OK || res.Name != "data.bin" || res.Path != src || res.Pieces == 0 || len(res.RootHash) != 64 || res.Error != "" {
		t.Fatalf("result %+v", res)
	}

	// Corrupt a byte: JSON says ok:false with the reason, and the
	// command still fails so `verify -json && next` gates correctly.
	raw, _ := os.ReadFile(src)
	raw[10] ^= 0xff
	os.WriteFile(src, raw, 0o644)
	out.Reset()
	if err := run([]string{"verify", "-json", man, src}, &out); err == nil {
		t.Fatal("corrupt file verified")
	}
	res = verifyResult{}
	decodeOne(t, &out, &res)
	if res.OK || res.Error == "" {
		t.Fatalf("failure result %+v", res)
	}
}

func TestManifestJSON(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "release.bin")
	os.WriteFile(src, bytes.Repeat([]byte("r"), 200), 0o644)
	man := filepath.Join(dir, "release.manifest.json")
	var out bytes.Buffer
	if err := run([]string{"manifest", "-json", "-piece-size", "64", "-o", man, src}, &out); err != nil {
		t.Fatal(err)
	}
	var sum manifestSummary
	decodeOne(t, &out, &sum)
	if sum.ManifestPath != man || sum.Name != "release.bin" || sum.Pieces != 4 || sum.MultiFile {
		t.Fatalf("summary %+v", sum)
	}
	// The file the JSON names is the manifest show -json reads back,
	// with the same root and no manifest_path of its own.
	out.Reset()
	if err := run([]string{"show", "-json", sum.ManifestPath}, &out); err != nil {
		t.Fatal(err)
	}
	var shown manifestSummary
	decodeOne(t, &out, &shown)
	if shown.RootHash != sum.RootHash || shown.ManifestPath != "" {
		t.Fatalf("shown %+v vs created %+v", shown, sum)
	}
	// Default output path is reported too, so a script never has to
	// guess where the manifest landed.
	out.Reset()
	if err := run([]string{"manifest", "-json", src}, &out); err != nil {
		t.Fatal(err)
	}
	sum = manifestSummary{}
	decodeOne(t, &out, &sum)
	if sum.ManifestPath != src+".manifest.json" {
		t.Fatalf("default manifest_path %q", sum.ManifestPath)
	}
}

func TestMagnetJSON(t *testing.T) {
	dir := t.TempDir()
	man := writeManifest(t, dir, "song.flac", bytes.Repeat([]byte("s"), 100), "64")
	var out bytes.Buffer
	err := run([]string{"magnet", "-json",
		"-tracker", "http://127.0.0.1:6969", "-tracker", "http://127.0.0.1:6969",
		"-peer", "127.0.0.1:6881", "-webseed", "https://example.com/song.flac", man}, &out)
	if err != nil {
		t.Fatal(err)
	}
	var res magnetResult
	decodeOne(t, &out, &res)
	// The duplicate tracker is reported once, as embedded.
	if len(res.Trackers) != 1 || res.Trackers[0] != "http://127.0.0.1:6969" {
		t.Fatalf("trackers %v", res.Trackers)
	}
	if len(res.Peers) != 1 || len(res.WebSeeds) != 1 || res.Name != "song.flac" || len(res.RootHash) != 64 {
		t.Fatalf("result %+v", res)
	}
	if strings.Count(res.Magnet, "tr=") != 1 {
		t.Fatalf("reported magnet still carries the duplicate tracker: %q", res.Magnet)
	}
	if !strings.HasPrefix(res.Magnet, "magnet:?") || res.TrustedKey != "" {
		t.Fatalf("result %+v", res)
	}
	// No hints: lists are empty arrays in the raw JSON, not null.
	out.Reset()
	if err := run([]string{"magnet", "-json", man}, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"trackers": []`, `"peers": []`, `"web_seeds": []`} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %s in %s", want, out.String())
		}
	}
}

func TestKeygenJSONNeverLeaksPrivateKey(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "pub.key")
	var out bytes.Buffer
	if err := run([]string{"keygen", "-json", "-o", key}, &out); err != nil {
		t.Fatal(err)
	}
	var res keygenResult
	decodeOne(t, &out, &res)
	if res.PrivateKeyPath != key || len(res.PublicKey) != 64 || res.Fingerprint == "" {
		t.Fatalf("result %+v", res)
	}
	seed, err := os.ReadFile(key)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), strings.TrimSpace(string(seed))) {
		t.Fatal("private key seed leaked into -json output")
	}
	info, err := os.Stat(key)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode %v, want 0600", info.Mode().Perm())
	}
}

func TestSignJSON(t *testing.T) {
	dir := t.TempDir()
	man := writeManifest(t, dir, "app.bin", bytes.Repeat([]byte("a"), 100), "64")
	key := filepath.Join(dir, "pub.key")
	var out bytes.Buffer
	if err := run([]string{"keygen", "-json", "-o", key}, &out); err != nil {
		t.Fatal(err)
	}
	var kg keygenResult
	decodeOne(t, &out, &kg)

	signed := filepath.Join(dir, "app.signed.json")
	out.Reset()
	if err := run([]string{"sign", "-json", "-key", key, "-o", signed, man}, &out); err != nil {
		t.Fatal(err)
	}
	var res signResult
	decodeOne(t, &out, &res)
	if res.ManifestPath != signed || res.Signer != kg.PublicKey || res.Fingerprint != kg.Fingerprint || len(res.RootHash) != 64 {
		t.Fatalf("result %+v vs keygen %+v", res, kg)
	}
	// Signing does not change the swarm: show -json on the signed
	// copy reports the same root, now with the signer.
	out.Reset()
	if err := run([]string{"show", "-json", signed}, &out); err != nil {
		t.Fatal(err)
	}
	var sum manifestSummary
	decodeOne(t, &out, &sum)
	if sum.RootHash != res.RootHash || !sum.Signed || sum.Signer != kg.PublicKey {
		t.Fatalf("summary %+v", sum)
	}
}

// Every -json command honours the one-document contract: stdout
// parses as a single JSON object with no human text around it.
func TestJSONOutputContract(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "file.bin")
	os.WriteFile(src, bytes.Repeat([]byte("j"), 100), 0o644)
	man := filepath.Join(dir, "file.manifest.json")
	key := filepath.Join(dir, "pub.key")
	cases := [][]string{
		{"keygen", "-json", "-o", key},
		{"manifest", "-json", "-piece-size", "64", "-o", man, src},
		{"show", "-json", man},
		{"verify", "-json", man, src},
		{"magnet", "-json", "-peer", "127.0.0.1:6881", man},
		{"sign", "-json", "-key", key, man},
		{"check", "-json", "-dir", filepath.Join(dir, "pieces"), man},
		{"version", "-json"},
	}
	for _, args := range cases {
		var out bytes.Buffer
		if err := run(args, &out); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		var doc map[string]any
		decodeOne(t, &out, &doc)
		if len(doc) == 0 {
			t.Fatalf("%v: empty JSON object", args)
		}
	}
	// Human output is unchanged when -json is absent.
	var out bytes.Buffer
	if err := run([]string{"show", man}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "name: file.bin") {
		t.Fatalf("human show output changed: %q", out.String())
	}
}
