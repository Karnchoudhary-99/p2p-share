package manifest

import (
	"fmt"
	"sort"
	"strings"
)

// Selection is a resolved subset of a multi-file manifest: the file
// entries chosen for a selective download and every piece index
// needed to reconstruct exactly those files. A piece may span a
// selected file and an unselected neighbour; such boundary pieces
// are included whole (pieces are the unit of transfer and of
// verification), so Pieces can cover a few bytes of files that are
// not themselves selected. Those bytes are never assembled.
type Selection struct {
	Files []FileEntry
	// Pieces is the sorted, de-duplicated set of piece indexes the
	// selected files need. It is empty when every selected file is
	// empty — there is nothing to download, only files to create.
	Pieces []int
	// Bytes is the total size of the selected files (not of Pieces,
	// which may include boundary bytes of unselected files).
	Bytes int64
}

// PieceRange returns the first and last piece indexes covering f.
// ok is false for an empty file, which needs no pieces.
func (m *Manifest) PieceRange(f FileEntry) (first, last int, ok bool) {
	if f.Size <= 0 || m.PieceSize <= 0 {
		return 0, 0, false
	}
	first = int(f.Offset / m.PieceSize)
	last = int((f.Offset + f.Size - 1) / m.PieceSize)
	return first, last, true
}

// Select resolves user-supplied paths against the file table. Each
// path is either an exact file path ("sub/b.txt") or a directory
// prefix ("sub" or "sub/") selecting every file under it. Paths are
// slash-separated, matching the manifest; duplicates and overlaps
// (a directory plus a file inside it) are de-duplicated, and the
// result is in manifest order regardless of the order asked for.
// An unknown path is an error naming it — silently downloading less
// than was asked for would be worse than failing.
func (m *Manifest) Select(paths []string) (*Selection, error) {
	if !m.IsMultiFile() {
		return nil, fmt.Errorf("manifest describes a single file; selective download needs a multi-file manifest")
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("no files selected")
	}
	chosen := make(map[string]bool, len(m.Files))
	for _, want := range paths {
		matched := 0
		for _, f := range m.Files {
			if f.Path == want || strings.HasPrefix(f.Path, strings.TrimSuffix(want, "/")+"/") {
				chosen[f.Path] = true
				matched++
			}
		}
		if matched == 0 {
			return nil, fmt.Errorf("no file or directory %q in manifest (see `show` for the file list)", want)
		}
	}
	// Pieces starts non-nil: swarm.DownloadOptions treats a nil
	// Wanted as "everything" and an empty one as "nothing", and a
	// selection of empty files must mean the latter.
	sel := &Selection{Pieces: []int{}}
	needed := make(map[int]bool)
	for _, f := range m.Files {
		if !chosen[f.Path] {
			continue
		}
		sel.Files = append(sel.Files, f)
		sel.Bytes += f.Size
		if first, last, ok := m.PieceRange(f); ok {
			for i := first; i <= last; i++ {
				needed[i] = true
			}
		}
	}
	for i := range needed {
		sel.Pieces = append(sel.Pieces, i)
	}
	sort.Ints(sel.Pieces)
	return sel, nil
}
