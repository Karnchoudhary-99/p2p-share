// Package store keeps verified pieces on disk, one file per piece, and
// tracks which pieces are held as a bitfield for peer exchange.
package store

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
)

// Store is a directory of verified pieces for one manifest. It is safe
// for concurrent use: the transfer engine serves and stores pieces
// from many peer goroutines at once.
type Store struct {
	dir string
	m   *manifest.Manifest
	// mu serialises Put so two peers delivering the same piece at the
	// same moment cannot interleave writes to one piece file.
	mu sync.Mutex
	// vmu guards verified; it is separate from mu because Put marks
	// a piece verified while holding mu.
	vmu sync.Mutex
	// verified remembers the on-disk stat (size + mtime) of pieces
	// whose hash has been checked, so GetRange can serve many blocks
	// of one piece without re-hashing it per block. A piece file
	// whose stat changes is re-verified before it is served again.
	verified map[int]verifiedStat
}

// Open creates (if needed) the piece directory for m under dir.
func Open(dir string, m *manifest.Manifest) (*Store, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return &Store{dir: dir, m: m, verified: make(map[int]verifiedStat)}, nil
}

// Manifest is the manifest this store holds pieces for.
func (s *Store) Manifest() *manifest.Manifest { return s.m }

// Dir is the directory piece files live in.
func (s *Store) Dir() string { return s.dir }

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
	s.mu.Lock()
	defer s.mu.Unlock()
	// Write to a unique temp file, then rename: a reader never sees a
	// half-written piece, and a crash mid-Put leaves at worst a stray
	// temp file, never a corrupt piece under its real name.
	f, err := os.CreateTemp(s.dir, ".put-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, s.piecePath(index)); err != nil {
		os.Remove(tmp)
		return err
	}
	// Put verified the bytes before writing, so the file now on disk
	// is known-good at its current stat.
	s.markVerified(index)
	// The verified piece supersedes any partial blocks saved for
	// it; leaving them would waste disk and confuse a later resume.
	s.DeletePartial(index)
	return nil
}

// ImportFile loads a complete local copy of the shared file into the
// store — how a seeder starts. The file must match the manifest
// exactly: same size, and every piece hash-verified by Put on the way
// in, so seeding a different or corrupt file fails loudly instead of
// serving bad pieces. Pieces already held are re-verified and kept.
func (s *Store) ImportFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() != s.m.Size {
		return fmt.Errorf("%s is %d bytes, manifest describes %d", path, info.Size(), s.m.Size)
	}
	for _, p := range s.m.Pieces {
		buf := make([]byte, p.Length)
		if _, err := f.ReadAt(buf, p.Offset); err != nil {
			return fmt.Errorf("read piece %d: %w", p.Index, err)
		}
		if err := s.Put(p.Index, buf); err != nil {
			return fmt.Errorf("piece %d: %w", p.Index, err)
		}
	}
	return nil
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
	s.markVerified(index)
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
// verifying each piece as it goes. For a multi-file manifest out is
// a directory and the tree is recreated under it.
func (s *Store) Assemble(out string) error {
	if !s.Complete() {
		return fmt.Errorf("missing %d pieces", len(s.Missing()))
	}
	if s.m.IsMultiFile() {
		return s.assembleMulti(out, s.m.Files)
	}
	// Assembled beside the destination and renamed over it only
	// once every piece verified: a piece corrupt on disk fails
	// the assembly without truncating whatever already sits at
	// out. See docs/safe-output.md.
	return writeFileAtomic(out, func(w io.Writer) error {
		for i := range s.m.Pieces {
			data, err := s.Get(i)
			if err != nil {
				return err
			}
			if _, err := w.Write(data); err != nil {
				return err
			}
		}
		return nil
	})
}

// writeFileAtomic writes dest by filling a temporary file in the
// same directory and renaming it over dest. The rename is atomic
// on one filesystem, so dest is always either the old contents or
// the complete new ones — never a truncated mix, even if the
// write fails or the process dies midway. A failed write removes
// the temporary file. An existing regular file's permissions are
// carried over; a new file gets 0644. A symlink at dest is
// replaced itself; its target is never written through.
func writeFileAtomic(dest string, write func(io.Writer) error) error {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if info, err := os.Lstat(dest); err == nil && info.Mode().IsRegular() {
		mode = info.Mode().Perm()
	}
	f, err := os.CreateTemp(dir, ".assemble-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	fail := func(err error) error {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := write(f); err != nil {
		return fail(err)
	}
	if err := f.Chmod(mode); err != nil {
		return fail(err)
	}
	// Flush before the rename so a power loss cannot leave the
	// new name pointing at unwritten blocks.
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		os.Remove(tmp)
		return err
	}
	// Best effort: make the rename itself durable. Some
	// filesystems/platforms refuse directory syncs; the rename
	// has still happened, so this never fails the write.
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}
