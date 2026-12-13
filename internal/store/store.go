// Package store keeps verified pieces on disk, one file per piece, and
// tracks which pieces are held as a bitfield for peer exchange.
package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
)

// Store is a directory of verified pieces for one manifest.
type Store struct {
	dir string
	m   *manifest.Manifest
}

// Open creates (if needed) the piece directory for m under dir.
func Open(dir string, m *manifest.Manifest) (*Store, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return &Store{dir: dir, m: m}, nil
}

func (s *Store) piecePath(index int) string {
	return filepath.Join(s.dir, fmt.Sprintf("%06d.piece", index))
}

// Put verifies data against the manifest before storing it; a corrupt
// piece is rejected and nothing is written.
func (s *Store) Put(index int, data []byte) error {
	if index < 0 || index >= len(s.m.Pieces) {
		return fmt.Errorf("piece index %d out of range", index)
	}
	if !s.m.VerifyPiece(index, data) {
		return errors.New("piece hash mismatch")
	}
	tmp := s.piecePath(index) + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, s.piecePath(index))
}

// Get returns a stored piece, re-verifying it on the way out so silent
// on-disk corruption is reported instead of served to a peer.
func (s *Store) Get(index int) ([]byte, error) {
	data, err := os.ReadFile(s.piecePath(index))
	if err != nil {
		return nil, err
	}
	if !s.m.VerifyPiece(index, data) {
		return nil, errors.New("stored piece is corrupt")
	}
	return data, nil
}

// Has reports whether a (verified at Put time) piece file exists.
func (s *Store) Has(index int) bool {
	_, err := os.Stat(s.piecePath(index))
	return err == nil
}

// Count returns how many pieces are held.
func (s *Store) Count() int {
	n := 0
	for i := range s.m.Pieces {
		if s.Has(i) {
			n++
		}
	}
	return n
}

// Complete reports whether every piece is held.
func (s *Store) Complete() bool { return s.Count() == len(s.m.Pieces) }

// Missing lists indexes not yet held, in order.
func (s *Store) Missing() []int {
	var out []int
	for i := range s.m.Pieces {
		if !s.Has(i) {
			out = append(out, i)
		}
	}
	return out
}

// Assemble writes the whole file to out once every piece is held,
// verifying each piece as it goes.
func (s *Store) Assemble(out string) error {
	if !s.Complete() {
		return fmt.Errorf("missing %d pieces", len(s.Missing()))
	}
	f, err := os.Create(out)
	if err != nil {
		return err
	}
	defer f.Close()
	for i := range s.m.Pieces {
		data, err := s.Get(i)
		if err != nil {
			return err
		}
		if _, err := f.Write(data); err != nil {
			return err
		}
	}
	return nil
}
