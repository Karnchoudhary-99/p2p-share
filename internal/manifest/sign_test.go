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

// Every field the signature claims to bind must actually break
// verification when altered — including the name, which the root
// hash alone does not cover for a single-file manifest.
func TestSignatureTamperingRejected(t *testing.T) {
	cases := map[string]func(m *Manifest){
		"renamed":       func(m *Manifest) { m.Name = "evil.txt" },
		"resized":       func(m *Manifest) { m.Size++ },
		"piece size":    func(m *Manifest) { m.PieceSize *= 2 },
		"root swapped":  func(m *Manifest) { m.RootHash = strings.Repeat("0", 64) },
		"piece dropped": func(m *Manifest) { m.Pieces = m.Pieces[:len(m.Pieces)-1] },
		"sig flipped":   func(m *Manifest) { m.Signature.Signature = flipHex(m.Signature.Signature) },
		"key swapped":   func(m *Manifest) { m.Signature.PublicKey = flipHex(m.Signature.PublicKey) },
		"algorithm":     func(m *Manifest) { m.Signature.Algorithm = "rsa" },
		"key truncated": func(m *Manifest) { m.Signature.PublicKey = m.Signature.PublicKey[:32] },
		"sig truncated": func(m *Manifest) { m.Signature.Signature = m.Signature.Signature[:64] },
		"sig not hex":   func(m *Manifest) { m.Signature.Signature = strings.Repeat("zz", 64) },
	}
	for name, tamper := range cases {
		t.Run(name, func(t *testing.T) {
			m, _, _ := signedFixture(t)
			tamper(m)
			if err := m.VerifySignature(); err == nil {
				t.Fatalf("VerifySignature accepted tampered manifest (%s)", name)
			}
			if err := m.Validate(); err == nil {
				t.Fatalf("Validate accepted tampered signed manifest (%s)", name)
			}
		})
	}
}

// flipHex changes the first hex digit to a different one.
func flipHex(s string) string {
	if s[0] == '0' {
		return "1" + s[1:]
	}
	return "0" + s[1:]
}

func TestRequireTrustedSigner(t *testing.T) {
	m, pub, _ := signedFixture(t)
	trusted := hex.EncodeToString(pub)
	if err := m.RequireTrustedSigner([]string{trusted}); err != nil {
		t.Fatalf("trusted signer rejected: %v", err)
	}
	// One trusted key among several still passes.
	otherPub, _, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.RequireTrustedSigner([]string{hex.EncodeToString(otherPub), trusted}); err != nil {
		t.Fatalf("signer second in list rejected: %v", err)
	}
	// A different signer is refused, and the error names the
	// fingerprint so the user can see who actually signed.
	err = m.RequireTrustedSigner([]string{hex.EncodeToString(otherPub)})
	if err == nil || !strings.Contains(err.Error(), m.SignerFingerprint()) {
		t.Fatalf("untrusted signer: err = %v, want fingerprint named", err)
	}
	// Unsigned fails a trust requirement outright.
	unsigned := *m
	unsigned.Signature = nil
	if err := unsigned.RequireTrustedSigner([]string{trusted}); err == nil {
		t.Fatal("unsigned manifest passed a trust requirement")
	}
	// A malformed trusted key is an error, never a silent pass.
	if err := m.RequireTrustedSigner([]string{"xyz"}); err == nil {
		t.Fatal("malformed trusted key accepted")
	}
}

// Re-signing with a second key replaces the signature cleanly, and
// signing an invalid manifest is refused without destroying the
// signature it already carried.
func TestResignAndInvalidSign(t *testing.T) {
	m, _, _ := signedFixture(t)
	pub2, priv2, err := GenerateKey()
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Sign(priv2); err != nil {
		t.Fatalf("re-sign: %v", err)
	}
	if m.SignerPublicKey() != hex.EncodeToString(pub2) {
		t.Fatal("re-sign did not replace the signer")
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("Validate re-signed: %v", err)
	}
	m.Name = "tampered.txt"
	if err := m.Sign(priv2); err == nil {
		// Name alone is not invalid per Validate; signing the new
		// name is the publisher's prerogative. Undo for the check
		// below by restoring a genuinely invalid state instead.
		m.Pieces = nil
	}
	m.Pieces = nil // pieces no longer sum to Size: invalid
	before := *m.Signature
	if err := m.Sign(priv2); err == nil {
		t.Fatal("Sign accepted an invalid manifest")
	}
	if *m.Signature != before {
		t.Fatal("failed Sign destroyed the existing signature")
	}
}
