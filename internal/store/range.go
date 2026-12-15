package store

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
)

// verifiedStat identifies one on-disk state of a piece file. If the
// file is replaced or modified, size or mtime changes and the piece
// is hash-checked again before any of it is served.
type verifiedStat struct {
	size    int64
	modNano int64
}

func statOf(info os.FileInfo) verifiedStat {
	return verifiedStat{size: info.Size(), modNano: info.ModTime().UnixNano()}
}

// markVerified records the piece file's current stat as hash-checked.
// Best effort: if the stat fails, the next GetRange simply verifies
// again.
func (s *Store) markVerified(index int) {
	info, err := os.Stat(s.piecePath(index))
	if err != nil {
		return
	}
	s.vmu.Lock()
	if s.verified == nil {
		s.verified = make(map[int]verifiedStat)
	}
	s.verified[index] = statOf(info)
	s.vmu.Unlock()
}

func (s *Store) isVerified(index int, info os.FileInfo) bool {
	s.vmu.Lock()
	defer s.vmu.Unlock()
	v, ok := s.verified[index]
	return ok && v == statOf(info)
}

// GetRange returns length bytes of a stored piece starting at begin —
// how one block of a piece is served without loading (or re-hashing)
// the whole piece per block. The piece is hash-verified before its
// first range is served from a given on-disk state, by streaming the
// file through the hash so even a piece far larger than memory is
// checked in bounded space; later ranges from the unchanged file
// skip the hash. A piece that fails verification is never served, in
// whole or in part.
func (s *Store) GetRange(index, begin, length int) ([]byte, error) {
	if index < 0 || index >= len(s.m.Pieces) {
		return nil, fmt.Errorf("piece index %d out of range", index)
	}
	pieceLen := s.m.Pieces[index].Length
	if begin < 0 || length <= 0 || int64(begin) > pieceLen-int64(length) {
		return nil, fmt.Errorf(
			"range [%d, +%d) is outside piece %d (%d bytes)",
			begin, length, index, pieceLen)
	}
	f, err := os.Open(s.piecePath(index))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() != pieceLen {
		return nil, errors.New("stored piece is corrupt")
	}
	if !s.isVerified(index, info) {
		h := sha256.New()
		if _, err := io.Copy(h, f); err != nil {
			return nil, err
		}
		if hex.EncodeToString(h.Sum(nil)) != s.m.Pieces[index].SHA256 {
			return nil, errors.New("stored piece is corrupt")
		}
		s.vmu.Lock()
		if s.verified == nil {
			s.verified = make(map[int]verifiedStat)
		}
		s.verified[index] = statOf(info)
		s.vmu.Unlock()
	}
	buf := make([]byte, length)
	if _, err := f.ReadAt(buf, int64(begin)); err != nil {
		return nil, err
	}
	return buf, nil
}
