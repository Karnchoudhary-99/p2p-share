package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Karnchoudhary-99/p2p-share/internal/magnet"
	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
)

// keygen writes a 0600 private key, prints the public key, and
// refuses to overwrite an existing key file.
func TestKeygen(t *testing.T) {
	dir := t.TempDir()
	key := filepath.Join(dir, "publisher.key")
	var out bytes.Buffer
	if err := run([]string{"keygen", "-o", key}, &out); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(key)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("key file permissions %o, want 600", perm)
	}
	priv, err := loadPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(priv.Public().(ed25519.PublicKey))
	if !strings.Contains(out.String(), "public key: "+pubHex) ||
		!strings.Contains(out.String(), "fingerprint: ") {
		t.Fatalf("keygen output %q", out.String())
	}
	if err := run([]string{"keygen", "-o", key}, &out); err == nil {
		t.Fatal("keygen overwrote an existing key")
	}
	// The key on disk is untouched by the refused overwrite.
	again, err := loadPrivateKey(key)
	if err != nil || !again.Equal(priv) {
		t.Fatalf("key changed after refused overwrite: %v", err)
	}
}

// manifest -sign-key signs at creation; show reports the signer;
// sign signs an existing manifest in place or to -o.
func TestSignFlows(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "hello.txt")
	os.WriteFile(src, bytes.Repeat([]byte("signed!"), 50), 0o644)
	key := filepath.Join(dir, "publisher.key")
	var out bytes.Buffer
	if err := run([]string{"keygen", "-o", key}, &out); err != nil {
		t.Fatal(err)
	}
	man := filepath.Join(dir, "hello.manifest.json")
	out.Reset()
	if err := run([]string{"manifest", "-piece-size", "64", "-sign-key", key, "-o", man, src}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "signer: ") || !strings.Contains(out.String(), "x.pk=") {
		t.Fatalf("signed manifest output lacks signer/pin: %q", out.String())
	}
	m, err := manifest.Load(man)
	if err != nil || !m.IsSigned() {
		t.Fatalf("manifest not signed: %v", err)
	}
	out.Reset()
	if err := run([]string{"show", man}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "signature: ed25519, verified") ||
		!strings.Contains(out.String(), m.SignerFingerprint()) {
		t.Fatalf("show output %q", out.String())
	}

	// Unsigned manifest: show says so, sign fixes it in place.
	plain := filepath.Join(dir, "plain.manifest.json")
	if err := run([]string{"manifest", "-piece-size", "64", "-o", plain, src}, &out); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run([]string{"show", plain}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "signature: none (unsigned)") {
		t.Fatalf("unsigned show output %q", out.String())
	}
	signedCopy := filepath.Join(dir, "signed-copy.json")
	out.Reset()
	if err := run([]string{"sign", "-key", key, "-o", signedCopy, plain}, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "signed "+signedCopy) {
		t.Fatalf("sign output %q", out.String())
	}
	if m2, err := manifest.Load(plain); err != nil || m2.IsSigned() {
		t.Fatalf("sign -o modified the input manifest: %v", err)
	}
	if m3, err := manifest.Load(signedCopy); err != nil || !m3.IsSigned() {
		t.Fatalf("signed copy not signed: %v", err)
	}
	// Bad usage fails loudly.
	for _, args := range [][]string{
		{"sign", plain},
		{"sign", "-key", filepath.Join(dir, "missing.key"), plain},
		{"manifest", "-sign-key", filepath.Join(dir, "missing.key"), "-o", filepath.Join(dir, "x.json"), src},
	} {
		if err := run(args, &out); err == nil {
			t.Errorf("run %v succeeded, want error", args)
		}
	}
}

// get -trusted-key refuses an unsigned or wrongly-signed manifest
// before any download, and accepts the right signer (here it then
// fails only for lack of peers, proving trust passed).
func TestGetTrustedKeyEnforcement(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "hello.txt")
	os.WriteFile(src, bytes.Repeat([]byte("trust me"), 40), 0o644)
	key := filepath.Join(dir, "publisher.key")
	var out bytes.Buffer
	if err := run([]string{"keygen", "-o", key}, &out); err != nil {
		t.Fatal(err)
	}
	priv, err := loadPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	pubHex := hex.EncodeToString(priv.Public().(ed25519.PublicKey))
	otherPub, _, err := manifest.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	otherHex := hex.EncodeToString(otherPub)

	signed := filepath.Join(dir, "signed.manifest.json")
	if err := run([]string{"manifest", "-piece-size", "64", "-sign-key", key, "-o", signed, src}, &out); err != nil {
		t.Fatal(err)
	}
	plain := filepath.Join(dir, "plain.manifest.json")
	if err := run([]string{"manifest", "-piece-size", "64", "-o", plain, src}, &out); err != nil {
		t.Fatal(err)
	}
	get := func(man, trusted string) error {
		return run([]string{"get", "-trusted-key", trusted,
			"-dir", filepath.Join(dir, "pieces-"+filepath.Base(man)+trusted[:6]),
			"-o", filepath.Join(dir, "out.txt"), man}, &out)
	}
	if err := get(signed, otherHex); err == nil || !strings.Contains(err.Error(), "untrusted key") {
		t.Fatalf("wrong signer: err = %v", err)
	}
	if err := get(plain, pubHex); err == nil || !strings.Contains(err.Error(), "unsigned") {
		t.Fatalf("unsigned with trust requirement: err = %v", err)
	}
	if err := get(signed, "not-a-key"); err == nil || !strings.Contains(err.Error(), "-trusted-key") {
		t.Fatalf("malformed trusted key: err = %v", err)
	}
	// Right signer: trust passes, failure is only "no peers".
	out.Reset()
	if err := get(signed, pubHex); err == nil || !strings.Contains(err.Error(), "no peers") {
		t.Fatalf("right signer: err = %v, output %q", err, out.String())
	}
	if !strings.Contains(out.String(), "publisher signature verified") {
		t.Fatalf("verified signer not reported: %q", out.String())
	}
}

// A magnet link's x.pk pin is enforced on the fetched manifest: a
// link pinning the wrong publisher is refused even though the
// seeder serves a perfectly valid signed manifest, and the right
// pin downloads end to end.
func TestMagnetSignerPinEnforced(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "hello.txt")
	data := bytes.Repeat([]byte("pinned publisher!"), 60)
	os.WriteFile(src, data, 0o644)
	key := filepath.Join(dir, "publisher.key")
	var out bytes.Buffer
	if err := run([]string{"keygen", "-o", key}, &out); err != nil {
		t.Fatal(err)
	}
	man := filepath.Join(dir, "hello.manifest.json")
	if err := run([]string{"manifest", "-piece-size", "128", "-sign-key", key, "-o", man, src}, &out); err != nil {
		t.Fatal(err)
	}
	m, addr, stop := startSeeder(t, dir, src, man)
	defer stop()

	otherPub, _, err := manifest.GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	wrong := &magnet.Link{RootHash: m.RootHash, Name: m.Name,
		Peers: []string{addr}, TrustedKey: hex.EncodeToString(otherPub)}
	dest := filepath.Join(dir, "copy.txt")
	err = run([]string{"get", "-dir", filepath.Join(dir, "pieces-wrong"),
		"-o", dest, wrong.String()}, &out)
	if err == nil || !strings.Contains(err.Error(), "untrusted key") {
		t.Fatalf("wrong pin: err = %v", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("output written despite failed trust check")
	}
	// The failed manifest must not be cached for the next run.
	if _, err := os.Stat(filepath.Join(dir, "pieces-wrong", "manifest.json")); !os.IsNotExist(err) {
		t.Fatal("untrusted fetched manifest was cached")
	}

	right, err := magnet.FromManifest(m, nil, []string{addr})
	if err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := run([]string{"get", "-dir", filepath.Join(dir, "pieces-right"),
		"-o", dest, right.String()}, &out); err != nil {
		t.Fatalf("right pin get: %v (%q)", err, out.String())
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("downloaded copy mismatch: %v", err)
	}
	if !strings.Contains(out.String(), "publisher signature verified") {
		t.Fatalf("verified signer not reported: %q", out.String())
	}
}
