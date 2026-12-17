package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
)

// keygen [-o keyfile] creates a publisher key pair. The private
// key (hex seed) is written to a new file with 0600 permissions —
// never over an existing file, because overwriting a publisher key
// would orphan every manifest signed with it and silently change
// who "the publisher" is. The public key and its fingerprint are
// printed: those are what leechers pin with -trusted-key.
func cmdKeygen(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("keygen", flag.ContinueOnError)
	output := fs.String("o", "p2p-share.key", "private key file to create")
	asJSON := fs.Bool("json", false, "print the public key and key path as JSON (never the private key)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return fmt.Errorf("usage: p2p-share keygen [-o keyfile] [-json]")
	}
	pub, priv, err := manifest.GenerateKey()
	if err != nil {
		return err
	}
	f, err := os.OpenFile(*output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if os.IsExist(err) {
			return fmt.Errorf("%s already exists; refusing to overwrite a publisher key (pass -o for a different file)", *output)
		}
		return err
	}
	if _, err := fmt.Fprintln(f, manifest.PrivateKeySeedHex(priv)); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(out, keygenResult{
			PrivateKeyPath: *output,
			PublicKey:      hex.EncodeToString(pub),
			Fingerprint:    manifest.Fingerprint(pub),
		})
	}
	fmt.Fprintf(out, "private key written to %s (keep it secret; anyone holding it can sign as you)\n", *output)
	fmt.Fprintf(out, "public key: %s\n", hex.EncodeToString(pub))
	fmt.Fprintf(out, "fingerprint: %s\n", manifest.Fingerprint(pub))
	return nil
}

// sign -key keyfile [-o out.json] <manifest.json> signs a manifest
// with a publisher key, in place unless -o names another file.
// Signing does not change the root hash, so a signed manifest
// joins the same swarm as the unsigned one.
func cmdSign(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("sign", flag.ContinueOnError)
	keyFile := fs.String("key", "", "publisher private key file (from keygen)")
	output := fs.String("o", "", "output manifest path (default: sign in place)")
	asJSON := fs.Bool("json", false, "print the signing result as JSON")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 || *keyFile == "" {
		return fmt.Errorf("usage: p2p-share sign -key keyfile [-o out.json] [-json] <manifest.json>")
	}
	priv, err := loadPrivateKey(*keyFile)
	if err != nil {
		return err
	}
	m, err := manifest.Load(fs.Arg(0))
	if err != nil {
		return err
	}
	if err := m.Sign(priv); err != nil {
		return err
	}
	dest := *output
	if dest == "" {
		dest = fs.Arg(0)
	}
	if err := m.Save(dest); err != nil {
		return err
	}
	if *asJSON {
		return writeJSON(out, signResult{
			ManifestPath: dest, RootHash: m.RootHash,
			Signer: m.SignerPublicKey(), Fingerprint: m.SignerFingerprint(),
		})
	}
	fmt.Fprintf(out, "signed %s (root %s)\nsigner: %s\nfingerprint: %s\n",
		dest, m.RootHash, m.SignerPublicKey(), m.SignerFingerprint())
	return nil
}

// loadPrivateKey reads a publisher key file written by keygen.
func loadPrivateKey(path string) (ed25519.PrivateKey, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	priv, err := manifest.ParsePrivateKey(strings.TrimSpace(string(data)))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return priv, nil
}

// signWithKeyFile signs m with the key in path; used by
// `manifest -sign-key` so a release can be signed at creation.
func signWithKeyFile(m *manifest.Manifest, path string) error {
	priv, err := loadPrivateKey(path)
	if err != nil {
		return err
	}
	return m.Sign(priv)
}

// enforceTrusted applies a -trusted-key decision (plus any magnet
// x.pk pin, already merged into trusted by the caller) to a
// manifest about to be seeded or downloaded. Malformed keys fail
// before anything else, so a typo'd pin can never degrade into an
// unpinned transfer. On success with a requirement in force, the
// verified signer is reported — trust decisions should be visible
// in the output, not silent.
func enforceTrusted(out io.Writer, m *manifest.Manifest, trusted []string) error {
	for _, t := range trusted {
		if _, err := manifest.ParsePublicKey(t); err != nil {
			return fmt.Errorf("-trusted-key: %w", err)
		}
	}
	if err := m.RequireTrustedSigner(trusted); err != nil {
		return err
	}
	if len(trusted) > 0 {
		fmt.Fprintf(out, "publisher signature verified (signer %s, fingerprint %s)\n",
			m.SignerPublicKey(), m.SignerFingerprint())
	}
	return nil
}
