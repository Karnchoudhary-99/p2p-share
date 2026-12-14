package store

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
)

// ImportPath loads a complete local copy into the store: a single
// file for a single-file manifest, or a directory tree for a
// multi-file manifest. Every piece is hash-verified by Put on the
// way in, so seeding a tree that differs from the manifest — wrong
// bytes, missing file, wrong size — fails loudly instead of serving
// bad pieces.
func (s *Store) ImportPath(path string) error {
	if !s.m.IsMultiFile() {
		return s.ImportFile(path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory; manifest describes %d files", path, len(s.m.Files))
	}
	// Open every file up front and check sizes before storing any
	// piece, so a mismatched tree fails before half-importing.
	handles := make([]*os.File, len(s.m.Files))
	defer func() {
		for _, f := range handles {
			if f != nil {
				f.Close()
			}
		}
	}()
	for i, entry := range s.m.Files {
		full := filepath.Join(path, filepath.FromSlash(entry.Path))
		f, err := os.Open(full)
		if err != nil {
			return fmt.Errorf("open %s: %w", entry.Path, err)
		}
		fi, err := f.Stat()
		if err != nil {
			f.Close()
			return err
		}
		if !fi.Mode().IsRegular() || fi.Size() != entry.Size {
			f.Close()
			return fmt.Errorf("%s is %d bytes, manifest describes %d", entry.Path, fi.Size(), entry.Size)
		}
		handles[i] = f
	}
	for _, p := range s.m.Pieces {
		buf := make([]byte, p.Length)
		if err := s.readStreamAt(handles, buf, p.Offset); err != nil {
			return fmt.Errorf("piece %d: %w", p.Index, err)
		}
		if err := s.Put(p.Index, buf); err != nil {
			return fmt.Errorf("piece %d: %w", p.Index, err)
		}
	}
	return nil
}

// readStreamAt fills buf from the concatenated file stream at
// offset, crossing file boundaries as needed. Empty files contribute
// no bytes and are skipped naturally.
func (s *Store) readStreamAt(handles []*os.File, buf []byte, offset int64) error {
	done := 0
	for done < len(buf) {
		pos := offset + int64(done)
		entry := s.m.FileAt(pos)
		if entry == nil {
			return fmt.Errorf("stream offset %d outside manifest", pos)
		}
		idx := fileIndex(s.m, entry.Path)
		want := int(entry.Offset + entry.Size - pos)
		if want > len(buf)-done {
			want = len(buf) - done
		}
		if _, err := handles[idx].ReadAt(buf[done:done+want], pos-entry.Offset); err != nil {
			return fmt.Errorf("read %s: %w", entry.Path, err)
		}
		done += want
	}
	return nil
}

func fileIndex(m *manifest.Manifest, path string) int {
	for i, f := range m.Files {
		if f.Path == path {
			return i
		}
	}
	return -1
}

// assembleMulti writes the downloaded tree under out (created if
// needed), splitting the verified piece stream back into files by
// the manifest table. Paths were validated as safe relative paths
// when the manifest loaded, and are re-checked here before joining,
// so a crafted manifest cannot write outside out.
func (s *Store) assembleMulti(out string) error {
	if info, err := os.Stat(out); err == nil && !info.IsDir() {
		return fmt.Errorf("%s exists and is not a directory", out)
	}
	// Cache pieces lazily: neighbouring files usually share the
	// boundary piece, and Get re-verifies on every read.
	cache := map[int][]byte{}
	piece := func(i int) ([]byte, error) {
		if data, ok := cache[i]; ok {
			return data, nil
		}
		data, err := s.Get(i)
		if err != nil {
			return nil, err
		}
		// Keep only the latest piece; the stream is read in order.
		cache = map[int][]byte{i: data}
		return data, nil
	}
	for _, entry := range s.m.Files {
		if !manifest.SafeRelPath(entry.Path) {
			return fmt.Errorf("unsafe file path %q in manifest", entry.Path)
		}
		dest := filepath.Join(out, filepath.FromSlash(entry.Path))
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		f, err := os.Create(dest)
		if err != nil {
			return err
		}
		var written int64
		for written < entry.Size {
			pos := entry.Offset + written
			idx := int(pos / s.m.PieceSize)
			data, err := piece(idx)
			if err != nil {
				f.Close()
				return err
			}
			start := pos - int64(idx)*s.m.PieceSize
			end := int64(len(data))
			if remain := entry.Size - written; end-start > remain {
				end = start + remain
			}
			if _, err := f.Write(data[start:end]); err != nil {
				f.Close()
				return err
			}
			written += end - start
		}
		if err := f.Close(); err != nil {
			return err
		}
	}
	return nil
}
