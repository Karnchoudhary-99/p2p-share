// Package manifest describes a shared file as a list of fixed-size pieces,
// each pinned by its SHA-256 hash. A leecher that trusts a manifest can
// verify every piece it receives from any peer.
package manifest

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// DefaultPieceSize is used when a caller passes a non-positive piece size.
const DefaultPieceSize = 256 * 1024

// Piece is one chunk of the file.
type Piece struct {
	Index  int    `json:"index"`
	Offset int64  `json:"offset"`
	Length int64  `json:"length"`
	SHA256 string `json:"sha256"` // hex-encoded
}

// FileEntry is one file inside a multi-file (directory) manifest.
// Path is slash-separated and relative to the shared root; Offset is
// where the file starts in the concatenated piece stream, so a piece
// may span the boundary between two files (as in BitTorrent).
type FileEntry struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	Offset int64  `json:"offset"`
}

// Manifest is the complete description of one shared file, or — when
// Files is non-empty — of a whole directory tree shared as one swarm.
type Manifest struct {
	Name      string      `json:"name"`
	Size      int64       `json:"size"`
	PieceSize int64       `json:"piece_size"`
	Files     []FileEntry `json:"files,omitempty"`
	Pieces    []Piece     `json:"pieces"`
	// RootHash is SHA-256 over the concatenated binary piece hashes;
	// two manifests with the same root describe identical content.
	RootHash string `json:"root_hash"`
	// Signature is an optional publisher signature (see sign.go).
	// It does not change the root hash or the swarm identity: a
	// signed and an unsigned copy of the same manifest describe
	// the same swarm, one just also proves who released it.
	Signature *Signature `json:"signature,omitempty"`
}

// Build reads path and returns its manifest. pieceSize <= 0 means default.
func Build(path string, pieceSize int64) (*Manifest, error) {
	if pieceSize <= 0 {
		pieceSize = DefaultPieceSize
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return nil, fmt.Errorf("%s is a directory", path)
	}
	m := &Manifest{Name: filepath.Base(path), Size: info.Size(), PieceSize: pieceSize}
	buf := make([]byte, pieceSize)
	for {
		n, rerr := io.ReadFull(f, buf)
		if n > 0 {
			sum := sha256.Sum256(buf[:n])
			m.Pieces = append(m.Pieces, Piece{
				Index:  len(m.Pieces),
				Offset: int64(len(m.Pieces)) * pieceSize,
				Length: int64(n),
				SHA256: hex.EncodeToString(sum[:]),
			})
		}
		if errors.Is(rerr, io.EOF) || errors.Is(rerr, io.ErrUnexpectedEOF) {
			break
		}
		if rerr != nil {
			return nil, rerr
		}
	}
	m.RootHash = m.computeRoot()
	return m, nil
}

// IsMultiFile reports whether this manifest describes a directory tree.
func (m *Manifest) IsMultiFile() bool { return len(m.Files) > 0 }

func (m *Manifest) computeRoot() string {
	h := sha256.New()
	if m.IsMultiFile() {
		// Bind the file table into the root: renaming, resizing or
		// reordering a file must yield a different swarm identity,
		// even when the concatenated bytes are unchanged. Single-file
		// manifests keep the original root so old manifests still load.
		h.Write([]byte("p2p-share/multi-file/v1\x00"))
		var num [8]byte
		for _, f := range m.Files {
			binary.BigEndian.PutUint64(num[:], uint64(len(f.Path)))
			h.Write(num[:])
			h.Write([]byte(f.Path))
			binary.BigEndian.PutUint64(num[:], uint64(f.Size))
			h.Write(num[:])
			binary.BigEndian.PutUint64(num[:], uint64(f.Offset))
			h.Write(num[:])
		}
	}
	for _, p := range m.Pieces {
		raw, _ := hex.DecodeString(p.SHA256)
		h.Write(raw)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Validate checks internal consistency: sequential indexes and offsets,
// lengths summing to Size, and a matching root hash.
func (m *Manifest) Validate() error {
	if m.PieceSize <= 0 {
		return errors.New("piece_size must be positive")
	}
	if err := m.validateFiles(); err != nil {
		return err
	}
	var total int64
	for i, p := range m.Pieces {
		if p.Index != i {
			return fmt.Errorf("piece %d has index %d", i, p.Index)
		}
		if p.Offset != int64(i)*m.PieceSize {
			return fmt.Errorf("piece %d has offset %d", i, p.Offset)
		}
		if p.Length <= 0 || p.Length > m.PieceSize {
			return fmt.Errorf("piece %d has length %d", i, p.Length)
		}
		if i < len(m.Pieces)-1 && p.Length != m.PieceSize {
			return fmt.Errorf("piece %d is short but not last", i)
		}
		if raw, err := hex.DecodeString(p.SHA256); err != nil || len(raw) != sha256.Size {
			return fmt.Errorf("piece %d has invalid sha256", i)
		}
		total += p.Length
	}
	if total != m.Size {
		return fmt.Errorf("pieces sum to %d, size is %d", total, m.Size)
	}
	if m.computeRoot() != m.RootHash {
		return errors.New("root hash mismatch")
	}
	// A signature, when present, must verify: a signed manifest
	// altered after signing is rejected everywhere a manifest is
	// loaded or received, not just where a caller remembers to
	// check. Unsigned manifests remain valid (signing is opt-in).
	if m.Signature != nil {
		if err := m.VerifySignature(); err != nil {
			return err
		}
	}
	return nil
}

// SafeRelPath reports whether p is a safe slash-separated relative
// path for a file inside a shared tree: no absolute paths, no ".."
// or "." segments, no empty segments, no backslashes or NUL. A
// manifest is untrusted input, so this is the gate that stops a
// crafted manifest writing outside the download directory.
func SafeRelPath(p string) bool {
	if p == "" || strings.ContainsAny(p, "\\\x00") || path.IsAbs(p) {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return false
		}
	}
	return path.Clean(p) == p
}

func (m *Manifest) validateFiles() error {
	if !m.IsMultiFile() {
		return nil
	}
	seen := make(map[string]bool, len(m.Files))
	var offset int64
	for i, f := range m.Files {
		if !SafeRelPath(f.Path) {
			return fmt.Errorf("file %d has unsafe path %q", i, f.Path)
		}
		if seen[f.Path] {
			return fmt.Errorf("duplicate file path %q", f.Path)
		}
		seen[f.Path] = true
		if f.Size < 0 {
			return fmt.Errorf("file %q has negative size", f.Path)
		}
		if f.Offset != offset {
			return fmt.Errorf("file %q has offset %d, want %d", f.Path, f.Offset, offset)
		}
		offset += f.Size
	}
	if offset != m.Size {
		return fmt.Errorf("files sum to %d, size is %d", offset, m.Size)
	}
	return nil
}

// VerifyPiece reports whether data matches piece index exactly.
func (m *Manifest) VerifyPiece(index int, data []byte) bool {
	if index < 0 || index >= len(m.Pieces) {
		return false
	}
	p := m.Pieces[index]
	if int64(len(data)) != p.Length {
		return false
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]) == p.SHA256
}

// Save writes the manifest as indented JSON.
func (m *Manifest) Save(path string) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

// Load reads and validates a manifest saved by Save.
func Load(path string) (*Manifest, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Decode(data)
}

// MaxEncodedSize caps a manifest received over the wire. Piece
// hashes dominate the size (~120 bytes of JSON per piece), so 16 MiB
// covers well over 100k pieces — far past any swarm this serves —
// while keeping a hostile peer from making us buffer unbounded JSON.
// It matches the wire protocol's payload cap, so a manifest that
// fits in one metadata message always decodes.
const MaxEncodedSize = 16 << 20

// Encode serialises the manifest as compact JSON for the wire. The
// manifest is validated first: a node must never serve metadata its
// own loader would reject.
func (m *Manifest) Encode() ([]byte, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	data, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	if len(data) > MaxEncodedSize {
		return nil, fmt.Errorf("encoded manifest is %d bytes, max %d", len(data), MaxEncodedSize)
	}
	return data, nil
}

// Decode parses and validates a manifest from JSON bytes — from a
// file (Load) or from a peer answering a metadata request. Trailing
// data after the JSON value is rejected, and the result is fully
// validated (piece table, file table, root hash), so callers only
// need to check the root hash is the swarm they asked for.
func Decode(data []byte) (*Manifest, error) {
	if len(data) > MaxEncodedSize {
		return nil, fmt.Errorf("encoded manifest is %d bytes, max %d", len(data), MaxEncodedSize)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	var m Manifest
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, errors.New("trailing data after manifest JSON")
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}
