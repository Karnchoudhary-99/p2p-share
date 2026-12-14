package manifest

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
)

// BuildPath builds a manifest for a regular file (Build) or, when
// path is a directory, a multi-file manifest for the whole tree
// (BuildDir). Symlinks inside a tree are rejected rather than
// followed: a shared tree must contain exactly the bytes its
// manifest hashes, never whatever a link points at on the seeder.
func BuildPath(path string, pieceSize int64) (*Manifest, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if info.IsDir() {
		return BuildDir(path, pieceSize)
	}
	return Build(path, pieceSize)
}

// BuildDir walks root in lexical path order, records every regular
// file (empty files included, empty directories skipped — they carry
// no bytes to share), and hashes the concatenation of all files as
// one piece stream. A piece may therefore span two files; assembly
// splits the stream back by the file table.
func BuildDir(root string, pieceSize int64) (*Manifest, error) {
	if pieceSize <= 0 {
		pieceSize = DefaultPieceSize
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%s is not a directory", root)
	}
	m := &Manifest{Name: filepath.Base(abs), PieceSize: pieceSize}
	err = filepath.WalkDir(abs, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s is a symlink; symlinks are not shared", p)
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return fmt.Errorf("%s is not a regular file", p)
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(abs, p)
		if err != nil {
			return err
		}
		slash := filepath.ToSlash(rel)
		if !SafeRelPath(slash) {
			return fmt.Errorf("%s does not map to a safe relative path", p)
		}
		m.Files = append(m.Files, FileEntry{Path: slash, Size: fi.Size(), Offset: m.Size})
		m.Size += fi.Size()
		return nil
	})
	if err != nil {
		return nil, err
	}
	// WalkDir already visits lexically, but sort explicitly so the
	// manifest (and root hash) never depends on walker internals.
	sort.Slice(m.Files, func(i, j int) bool { return m.Files[i].Path < m.Files[j].Path })
	var offset int64
	for i := range m.Files {
		m.Files[i].Offset = offset
		offset += m.Files[i].Size
	}
	if len(m.Files) == 0 {
		return nil, fmt.Errorf("%s contains no files to share", root)
	}
	if err := m.hashStream(abs); err != nil {
		return nil, err
	}
	m.RootHash = m.computeRoot()
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return m, nil
}

// hashStream fills m.Pieces by reading the files in table order as
// one continuous stream, carrying a partial piece across file
// boundaries. Each file's size is re-checked while reading so a file
// that changes under the walk fails loudly instead of producing a
// manifest that matches nothing on disk.
func (m *Manifest) hashStream(root string) error {
	buf := make([]byte, 0, m.PieceSize)
	flush := func() {
		sum := sha256.Sum256(buf)
		m.Pieces = append(m.Pieces, Piece{
			Index:  len(m.Pieces),
			Offset: int64(len(m.Pieces)) * m.PieceSize,
			Length: int64(len(buf)),
			SHA256: hex.EncodeToString(sum[:]),
		})
		buf = buf[:0]
	}
	for _, entry := range m.Files {
		f, err := os.Open(filepath.Join(root, filepath.FromSlash(entry.Path)))
		if err != nil {
			return err
		}
		var read int64
		chunk := make([]byte, 64*1024)
		for {
			n, rerr := f.Read(chunk)
			if n > 0 {
				read += int64(n)
				data := chunk[:n]
				for len(data) > 0 {
					room := int(m.PieceSize) - len(buf)
					if room > len(data) {
						room = len(data)
					}
					buf = append(buf, data[:room]...)
					data = data[room:]
					if int64(len(buf)) == m.PieceSize {
						flush()
					}
				}
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				f.Close()
				return rerr
			}
		}
		f.Close()
		if read != entry.Size {
			return fmt.Errorf("%s changed size while hashing (%d -> %d)", entry.Path, entry.Size, read)
		}
	}
	if len(buf) > 0 {
		flush()
	}
	return nil
}

// FileAt returns the file entry covering stream offset, or nil when
// offset is outside the shared stream.
func (m *Manifest) FileAt(offset int64) *FileEntry {
	for i := range m.Files {
		f := &m.Files[i]
		if offset >= f.Offset && offset < f.Offset+f.Size {
			return f
		}
	}
	return nil
}
