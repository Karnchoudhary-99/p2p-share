package main

import (
	"encoding/json"
	"io"

	"github.com/Karnchoudhary-99/p2p-share/internal/magnet"
	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
)

// writeJSON prints v as one indented JSON document. Commands that
// accept -json print exactly this and nothing else on stdout, so a
// script can parse the whole stream; human progress and errors stay
// on stderr (main prints the returned error there). Field names are
// snake_case and stable: new fields may be added, existing ones are
// never renamed or repurposed. See docs/json-output.md.
func writeJSON(out io.Writer, v any) error {
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	// Magnet links carry & separators; HTML-escaping them to
	// \u0026 is valid JSON but hostile to copy-paste from a log.
	enc.SetEscapeHTML(false)
	return enc.Encode(v)
}

// orEmpty keeps JSON arrays as [] rather than null for list fields,
// so consumers never need a null check before ranging.
func orEmpty(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// fileSummary is one entry of a multi-file manifest in -json output.
// FirstPiece/LastPiece are the piece range a selective download of
// this file would fetch, boundary pieces included; both are omitted
// for an empty file, which no piece covers.
type fileSummary struct {
	Path       string `json:"path"`
	Size       int64  `json:"size"`
	Offset     int64  `json:"offset"`
	FirstPiece *int   `json:"first_piece,omitempty"`
	LastPiece  *int   `json:"last_piece,omitempty"`
}

// manifestSummary is the -json shape shared by show and manifest:
// everything the human summary prints, as fields. Signer and
// Fingerprint are present only for a signed manifest; Files only
// for a multi-file (tree) manifest; ManifestPath only when the
// command wrote the manifest file (manifest, not show).
type manifestSummary struct {
	Name         string        `json:"name"`
	Size         int64         `json:"size"`
	PieceSize    int64         `json:"piece_size"`
	Pieces       int           `json:"pieces"`
	RootHash     string        `json:"root_hash"`
	MultiFile    bool          `json:"multi_file"`
	Signed       bool          `json:"signed"`
	Signer       string        `json:"signer,omitempty"`
	Fingerprint  string        `json:"fingerprint,omitempty"`
	Magnet       string        `json:"magnet,omitempty"`
	ManifestPath string        `json:"manifest_path,omitempty"`
	Files        []fileSummary `json:"files,omitempty"`
}

func summarizeManifest(m *manifest.Manifest) manifestSummary {
	sum := manifestSummary{
		Name: m.Name, Size: m.Size, PieceSize: m.PieceSize,
		Pieces: len(m.Pieces), RootHash: m.RootHash,
		MultiFile: m.IsMultiFile(), Signed: m.IsSigned(),
	}
	if m.IsSigned() {
		sum.Signer = m.SignerPublicKey()
		sum.Fingerprint = m.SignerFingerprint()
	}
	if link, err := magnet.FromManifest(m, nil, nil); err == nil {
		sum.Magnet = link.String()
	}
	for _, f := range m.Files {
		fs := fileSummary{Path: f.Path, Size: f.Size, Offset: f.Offset}
		if first, last, ok := m.PieceRange(f); ok {
			fs.FirstPiece, fs.LastPiece = &first, &last
		}
		sum.Files = append(sum.Files, fs)
	}
	return sum
}

// verifyResult is the -json shape of verify. It is printed on
// failure too (ok:false, error naming the first bad piece), and the
// command still exits non-zero: scripts get the detail on stdout
// and the verdict in the exit code, like check -json.
type verifyResult struct {
	OK       bool   `json:"ok"`
	Name     string `json:"name"`
	Path     string `json:"path"`
	Pieces   int    `json:"pieces"`
	RootHash string `json:"root_hash"`
	Error    string `json:"error,omitempty"`
}

// magnetResult is the -json shape of magnet: the link plus the
// hints exactly as embedded in it (parsed back out of the built
// link, so deduplication and validation are already applied).
// Lists are [] when empty, never null; TrustedKey is present only
// when the manifest is signed and the link pins its signer.
type magnetResult struct {
	Magnet     string   `json:"magnet"`
	RootHash   string   `json:"root_hash"`
	Name       string   `json:"name,omitempty"`
	Trackers   []string `json:"trackers"`
	Peers      []string `json:"peers"`
	WebSeeds   []string `json:"web_seeds"`
	TrustedKey string   `json:"trusted_key,omitempty"`
}

// keygenResult is the -json shape of keygen. It names where the
// private key was written and carries only public material: the
// private seed itself never appears in output, JSON or otherwise,
// so captured logs cannot leak the publisher identity.
type keygenResult struct {
	PrivateKeyPath string `json:"private_key_path"`
	PublicKey      string `json:"public_key"`
	Fingerprint    string `json:"fingerprint"`
}

// signResult is the -json shape of sign.
type signResult struct {
	ManifestPath string `json:"manifest_path"`
	RootHash     string `json:"root_hash"`
	Signer       string `json:"signer"`
	Fingerprint  string `json:"fingerprint"`
}
