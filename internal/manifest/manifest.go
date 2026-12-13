// Package manifest describes a shared file as a list of fixed-size pieces,
// each pinned by its SHA-256 hash. A leecher that trusts a manifest can
// verify every piece it receives from any peer.
package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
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

// Manifest is the complete description of one shared file.
type Manifest struct {
	Name      string  `json:"name"`
	Size      int64   `json:"size"`
	PieceSize int64   `json:"piece_size"`
	Pieces    []Piece `json:"pieces"`
	// RootHash is SHA-256 over the concatenated binary piece hashes;
	// two manifests with the same root describe identical content.
	RootHash string `json:"root_hash"`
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

func (m *Manifest) computeRoot() string {
	h := sha256.New()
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
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}
