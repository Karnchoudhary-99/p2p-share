package manifest

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// SignatureAlgorithmEd25519 is the only manifest signature algorithm.
const SignatureAlgorithmEd25519 = "ed25519"

// Signature is an optional publisher signature over a manifest. It
// answers a question the root hash cannot: not just "is this the
// content the root names?" but "did the publisher I trust release
// this manifest?" A signed manifest that has been altered after
// signing fails Validate, so Load, Decode and metadata exchange all
// reject it without callers remembering a separate check. An
// unsigned manifest stays valid — signing is opt-in — but a caller
// with a trusted key can require a signature with
// RequireTrustedSigner.
type Signature struct {
	Algorithm string `json:"algorithm"`
	// PublicKey is the signer's Ed25519 public key, hex-encoded.
	PublicKey string `json:"public_key"`
	// Signature is the Ed25519 signature over signingPayload,
	// hex-encoded.
	Signature string `json:"signature"`
}

// signingPayload is the canonical byte string a signature covers:
// a domain separator, then every manifest field that names the
// content. The root hash already binds the piece hashes (and, for
// multi-file manifests, the file table); the name, sizes and file
// table are bound explicitly here too, so renaming a signed
// single-file manifest or resizing a file breaks the signature
// even where the root alone would not notice. Length prefixes keep
// field boundaries unambiguous — no two different manifests can
// produce the same payload by shifting bytes between fields.
func (m *Manifest) signingPayload() []byte {
	var buf bytes.Buffer
	buf.WriteString("p2p-share/signed-manifest/v1\x00")
	writeLP := func(b []byte) {
		var num [8]byte
		binary.BigEndian.PutUint64(num[:], uint64(len(b)))
		buf.Write(num[:])
		buf.Write(b)
	}
	writeU64 := func(n int64) {
		var num [8]byte
		binary.BigEndian.PutUint64(num[:], uint64(n))
		buf.Write(num[:])
	}
	writeLP([]byte(m.Name))
	writeU64(m.Size)
	writeU64(m.PieceSize)
	root, _ := hex.DecodeString(m.RootHash)
	writeLP(root)
	writeU64(int64(len(m.Files)))
	for _, f := range m.Files {
		writeLP([]byte(f.Path))
		writeU64(f.Size)
		writeU64(f.Offset)
	}
	writeU64(int64(len(m.Pieces)))
	return buf.Bytes()
}

// Sign signs the manifest with priv, replacing any existing
// signature. The manifest must be valid (ignoring a previous
// signature): signing a manifest its own loader would reject would
// only produce a signed file nobody can open.
func (m *Manifest) Sign(priv ed25519.PrivateKey) error {
	if len(priv) != ed25519.PrivateKeySize {
		return fmt.Errorf("private key is %d bytes, want %d", len(priv), ed25519.PrivateKeySize)
	}
	prev := m.Signature
	m.Signature = nil
	if err := m.Validate(); err != nil {
		m.Signature = prev
		return fmt.Errorf("refusing to sign invalid manifest: %w", err)
	}
	pub := priv.Public().(ed25519.PublicKey)
	m.Signature = &Signature{
		Algorithm: SignatureAlgorithmEd25519,
		PublicKey: hex.EncodeToString(pub),
		Signature: hex.EncodeToString(ed25519.Sign(priv, m.signingPayload())),
	}
	return nil
}

// IsSigned reports whether the manifest carries a signature. It
// does not verify it; Validate does that.
func (m *Manifest) IsSigned() bool { return m.Signature != nil }

// VerifySignature checks the manifest's signature. An unsigned
// manifest is an error here — callers that accept unsigned
// manifests check IsSigned first — because silently treating "no
// signature" as "signature ok" is how verification gets bypassed.
func (m *Manifest) VerifySignature() error {
	if m.Signature == nil {
		return errors.New("manifest is unsigned")
	}
	s := m.Signature
	if s.Algorithm != SignatureAlgorithmEd25519 {
		return fmt.Errorf("unsupported signature algorithm %q", s.Algorithm)
	}
	pub, err := ParsePublicKey(s.PublicKey)
	if err != nil {
		return fmt.Errorf("signature public key: %w", err)
	}
	sig, err := hex.DecodeString(strings.TrimSpace(s.Signature))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return fmt.Errorf("signature is not %d hex-encoded bytes", ed25519.SignatureSize)
	}
	if !ed25519.Verify(pub, m.signingPayload(), sig) {
		return errors.New("manifest signature does not verify (altered after signing, or wrong key)")
	}
	return nil
}

// SignerPublicKey returns the signer's public key, hex-encoded, or
// "" for an unsigned manifest.
func (m *Manifest) SignerPublicKey() string {
	if m.Signature == nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(m.Signature.PublicKey))
}

// SignerFingerprint returns the signer's key fingerprint (see
// Fingerprint), or "" for an unsigned manifest. The fingerprint is
// what a human compares out of band; the full key is what
// RequireTrustedSigner checks.
func (m *Manifest) SignerFingerprint() string {
	pub, err := ParsePublicKey(m.SignerPublicKey())
	if err != nil {
		return ""
	}
	return Fingerprint(pub)
}

// Fingerprint is the SHA-256 of a public key, hex-encoded — short
// enough to read aloud, long enough that a lookalike key is not a
// practical concern.
func Fingerprint(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:])
}

// RequireTrustedSigner enforces a trust decision: the manifest
// must be signed, the signature must verify, and the signer must
// be one of trusted (hex-encoded public keys). An empty trusted
// list imposes no requirement and returns nil, so callers can pass
// their flag values straight through. This is the check that stops
// a peer substituting a manifest for different content signed by
// nobody the leecher trusts — the root hash alone cannot, because
// whoever substitutes the manifest also chooses the root.
func (m *Manifest) RequireTrustedSigner(trusted []string) error {
	if len(trusted) == 0 {
		return nil
	}
	if err := m.VerifySignature(); err != nil {
		return fmt.Errorf("trusted signer required: %w", err)
	}
	signer, err := ParsePublicKey(m.SignerPublicKey())
	if err != nil {
		return err
	}
	for _, t := range trusted {
		pub, err := ParsePublicKey(t)
		if err != nil {
			return fmt.Errorf("trusted key: %w", err)
		}
		if bytes.Equal(pub, signer) {
			return nil
		}
	}
	return fmt.Errorf("manifest signed by untrusted key %s (fingerprint %s)",
		m.SignerPublicKey(), m.SignerFingerprint())
}

// GenerateKey creates a fresh Ed25519 publisher key pair.
func GenerateKey() (ed25519.PublicKey, ed25519.PrivateKey, error) {
	return ed25519.GenerateKey(rand.Reader)
}

// ParsePublicKey parses a hex-encoded Ed25519 public key.
func ParsePublicKey(s string) (ed25519.PublicKey, error) {
	raw, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("public key is not %d hex-encoded bytes", ed25519.PublicKeySize)
	}
	return ed25519.PublicKey(raw), nil
}

// ParsePrivateKey parses a publisher private key as hex: either
// the 32-byte seed (what keygen writes) or the full 64-byte
// private key. Anything else is rejected rather than guessed at.
func ParsePrivateKey(s string) (ed25519.PrivateKey, error) {
	raw, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil {
		return nil, errors.New("private key is not hex-encoded")
	}
	switch len(raw) {
	case ed25519.SeedSize:
		return ed25519.NewKeyFromSeed(raw), nil
	case ed25519.PrivateKeySize:
		return ed25519.PrivateKey(raw), nil
	default:
		return nil, fmt.Errorf("private key is %d bytes, want %d (seed) or %d",
			len(raw), ed25519.SeedSize, ed25519.PrivateKeySize)
	}
}

// PrivateKeySeedHex renders a private key as its hex-encoded seed:
// the form keygen writes to disk. The seed alone rebuilds the key,
// so it is exactly as secret as the key itself.
func PrivateKeySeedHex(priv ed25519.PrivateKey) string {
	return hex.EncodeToString(priv.Seed())
}
