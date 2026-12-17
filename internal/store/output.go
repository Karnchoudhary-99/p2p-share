package store

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
)

// OutputConflict reports whether assembling to dest would
// overwrite something that is not already exactly the expected
// content. It returns the first conflicting path and a plain
// reason, or empty strings when assembly is safe: nothing is
// there, or what is there is proven identical, so replacing it
// loses nothing. sel nil means the whole manifest; a selection
// checks only the files it would write, so selections merge into
// an existing tree and unrelated files never conflict.
//
// The proof differs by shape. A single file is checked against
// the manifest itself — size plus every piece hash — so it works
// before any piece is downloaded. A tree file has no hash of its
// own in the manifest (pieces span file boundaries), so it is
// compared byte-for-byte against the held pieces; a same-size
// tree file whose pieces are not held yet cannot be proven
// identical and conflicts, which is the safe answer before a
// download. Symlinks always conflict: assembly replaces the link
// itself, never writes through it, and that swap should be an
// explicit choice. See docs/safe-output.md.
func (s *Store) OutputConflict(dest string, sel *manifest.Selection) (path, reason string, err error) {
	if !s.m.IsMultiFile() {
		return s.singleOutputConflict(dest)
	}
	files := s.m.Files
	if sel != nil {
		files = sel.Files
	}
	return s.treeOutputConflict(dest, files)
}

func (s *Store) singleOutputConflict(dest string) (string, string, error) {
	info, err := os.Lstat(dest)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", "", nil
		}
		if errors.Is(err, syscall.ENOTDIR) {
			return dest, "a parent path component is not a directory", nil
		}
		return "", "", err
	}
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		return dest, "it is a symlink", nil
	case info.IsDir():
		return dest, "it is a directory and the manifest is a single file", nil
	case !info.Mode().IsRegular():
		return dest, "it is not a regular file", nil
	case info.Size() != s.m.Size:
		return dest, fmt.Sprintf("it is %d bytes and the manifest describes %d", info.Size(), s.m.Size), nil
	}
	f, err := os.Open(dest)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	for _, p := range s.m.Pieces {
		buf := make([]byte, p.Length)
		if _, err := io.ReadFull(f, buf); err != nil {
			return "", "", fmt.Errorf("read %s: %w", dest, err)
		}
		if !s.m.VerifyPiece(p.Index, buf) {
			return dest, "its contents do not match the manifest", nil
		}
	}
	return "", "", nil
}

func (s *Store) treeOutputConflict(dest string, files []manifest.FileEntry) (string, string, error) {
	info, err := os.Lstat(dest)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", "", nil
		}
		if errors.Is(err, syscall.ENOTDIR) {
			return dest, "a parent path component is not a directory", nil
		}
		return "", "", err
	}
	switch {
	case info.Mode()&os.ModeSymlink != 0:
		return dest, "it is a symlink", nil
	case !info.IsDir():
		return dest, "it exists and is not a directory", nil
	}
	for _, entry := range files {
		if !manifest.SafeRelPath(entry.Path) {
			return "", "", fmt.Errorf("unsafe file path %q in manifest", entry.Path)
		}
		full := filepath.Join(dest, filepath.FromSlash(entry.Path))
		fi, err := os.Lstat(full)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if errors.Is(err, syscall.ENOTDIR) {
				return full, "a parent path component is not a directory", nil
			}
			return "", "", err
		}
		switch {
		case fi.Mode()&os.ModeSymlink != 0:
			return full, "it is a symlink", nil
		case fi.IsDir():
			return full, "it is a directory", nil
		case !fi.Mode().IsRegular():
			return full, "it is not a regular file", nil
		case fi.Size() != entry.Size:
			return full, fmt.Sprintf("it is %d bytes and the manifest describes %d", fi.Size(), entry.Size), nil
		case entry.Size == 0:
			continue
		}
		same, proven, err := s.treeFileMatches(full, entry)
		if err != nil {
			return "", "", err
		}
		if !proven {
			return full, "it cannot be proven identical until its pieces are held", nil
		}
		if !same {
			return full, "its contents do not match the manifest", nil
		}
	}
	return "", "", nil
}

// treeFileMatches compares an existing tree file against the
// bytes its manifest entry describes, taken from the held pieces.
// proven is false when a covering piece is not held, so no
// comparison is possible yet.
func (s *Store) treeFileMatches(full string, entry manifest.FileEntry) (same, proven bool, err error) {
	first := int(entry.Offset / s.m.PieceSize)
	last := int((entry.Offset + entry.Size - 1) / s.m.PieceSize)
	for i := first; i <= last; i++ {
		if !s.Has(i) {
			return false, false, nil
		}
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return false, false, err
	}
	var done int64
	for done < entry.Size {
		pos := entry.Offset + done
		idx := int(pos / s.m.PieceSize)
		piece, err := s.Get(idx)
		if err != nil {
			return false, false, fmt.Errorf("piece %d: %w", idx, err)
		}
		start := pos - int64(idx)*s.m.PieceSize
		end := int64(len(piece))
		if remain := entry.Size - done; end-start > remain {
			end = start + remain
		}
		if !bytes.Equal(data[done:done+(end-start)], piece[start:end]) {
			return false, true, nil
		}
		done += end - start
	}
	return true, true, nil
}
