package manifest

import (
	"crypto/ed25519"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// signedFixture builds a small manifest and signs it, returning the
// manifest and the publisher keys.
func signedFixture(t *testing.T) (*Manifest, ed25519.PublicKey, ed25519.PrivateKey) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(path, []byte(strings.Repeat("hello p2p ", 40)), 0o644); err != nil {
		t.Fatal(err)
	}
	m, err := Build(path, 64)
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Sign(priv); err != nil {
		t.Fatal(err)
	}
	return m, pub, priv
}

func TestSignAndVerifyRoundTrip(t *testing.T) {
	m, pub, _ := signedFixture(t)
	if !m.IsSigned() {
		t.Fatal("signed manifest reports unsigned")
	}
	if err := m.VerifySignature(); err != nil {
		t.Fatalf("VerifySignature: %v", err)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("Validate signed: %v", err)
	}
	if got, want := m.SignerPublicKey(), hex.EncodeToString(pub); got != want {
		t.Fatalf("SignerPublicKey = %s, want %s", got, want)
	}
	if got, want := m.SignerFingerprint(), Fingerprint(pub); got != want {
		t.Fatalf("SignerFingerprint = %s, want %s", got, want)
	}
	// Signing must not change the swarm identity.
	unsigned := *m
	unsigned.Signature = nil
	if unsigned.RootHash != m.RootHash {
		t.Fatal("signing changed the root hash")
	}
	// The signature survives the JSON round trip used by Save/Load
	// and by metadata exchange.
	data, err := m.Encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := Decode(data)
	if err != nil {
		t.Fatalf("Decode signed: %v", err)
	}
	if !back.IsSigned() || back.SignerPublicKey() != m.SignerPublicKey() {
		t.Fatal("signature lost in encode/decode round trip")
	}
}

func TestUnsignedManifestStaysValid(t *testing.T) {
	m, _, _ := signedFixture(t)
	m.Signature = nil
	if m.IsSigned() {
		t.Fatal("unsigned manifest reports signed")
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("Validate unsigned: %v", err)
	}
	if err := m.VerifySignature(); err == nil {
		t.Fatal("VerifySignature accepted an unsigned manifest")
	}
	if m.SignerPublicKey() != "" || m.SignerFingerprint() != "" {
		t.Fatal("unsigned manifest reports a signer")
	}
	// No trusted keys configured means no requirement.
	if err := m.RequireTrustedSigner(nil); err != nil {
		t.Fatalf("RequireTrustedSigner(nil): %v", err)
	}
}

func TestKeyParsing(t *testing.T) {
	pub, priv, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	seedHex := PrivateKeySeedHex(priv)
	back, err := ParsePrivateKey(seedHex)
	if err != nil {
		t.Fatalf("ParsePrivateKey(seed): %v", err)
	}
	if !back.Equal(priv) {
		t.Fatal("seed round trip changed the key")
	}
	full, err := ParsePrivateKey(hex.EncodeToString(priv))
	if err != nil || !full.Equal(priv) {
		t.Fatalf("ParsePrivateKey(full): %v", err)
	}
	if _, err := ParsePrivateKey("not hex"); err == nil {
		t.Fatal("ParsePrivateKey accepted non-hex")
	}
	if _, err := ParsePrivateKey(hex.EncodeToString([]byte{1, 2, 3})); err == nil {
		t.Fatal("ParsePrivateKey accepted a short key")
	}
	gotPub, err := ParsePublicKey(hex.EncodeToString(pub))
	if err != nil || !gotPub.Equal(pub) {
		t.Fatalf("ParsePublicKey: %v", err)
	}
	if _, err := ParsePublicKey(hex.EncodeToString(pub[:16])); err == nil {
		t.Fatal("ParsePublicKey accepted a short key")
	}
	if err := (&Manifest{}).Sign(ed25519.PrivateKey{1}); err == nil {
		t.Fatal("Sign accepted a short private key")
	}
}
