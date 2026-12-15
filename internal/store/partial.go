package store

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Partial pieces: blocks of a piece that arrived before a download
// was interrupted, kept on disk so the next run resumes mid-piece
// instead of re-fetching blocks it already has. A partial is NOT a
// verified piece — its blocks are untrusted until the assembled
// piece passes the manifest hash, exactly like blocks still in
// memory — so it lives in a separate file (<index>.partial) that
// Has/Count/Assemble never look at, and Put deletes it when the
// verified piece lands.
//
// File format (all integers big-endian):
//
//	magic "PSPART01" | blockSize u32 | pieceLen u32 |
//	then one record per block: begin u32 | length u32 | data
//
// Records are appended as blocks arrive, so persisting a block
// costs one write of that block — never a rewrite of the blocks
// already saved, which matters when a piece is larger than the
// wire payload cap and arrives as a thousand blocks. A crash
// mid-append leaves a truncated last record, which LoadPartial
// ignores; earlier records are intact. Appends are not fsynced:
// this survives the process dying (Ctrl-C, kill, crash), which is
// the interruption resume exists for, not power loss.
var partialMagic = []byte("PSPART01")

const partialHeaderLen = 8 + 4 + 4 // magic + blockSize + pieceLen
const partialRecordLen = 4 + 4     // begin + length

// Partial is one piece's worth of resumed blocks: Data is a
// piece-length buffer with the blocks marked in Have filled in.
type Partial struct {
	Index     int
	BlockSize int
	Have      []bool
	Data      []byte
}

// Received counts the blocks present.
func (p *Partial) Received() int {
	n := 0
	for _, held := range p.Have {
		if held {
			n++
		}
	}
	return n
}

func (s *Store) partialPath(index int) string {
	return filepath.Join(s.dir, fmt.Sprintf("%06d.partial", index))
}

// blockGrid is the number of blocks a piece of pieceLen splits into
// at blockSize.
func blockGrid(pieceLen, blockSize int) int {
	return (pieceLen + blockSize - 1) / blockSize
}

// blockLenAt is the grid length of the block starting at begin; the
// last block of a piece may be short.
func blockLenAt(pieceLen, blockSize, begin int) int {
	if begin+blockSize > pieceLen {
		return pieceLen - begin
	}
	return blockSize
}

func (s *Store) checkPartialArgs(index, blockSize int) (pieceLen int, err error) {
	if index < 0 || index >= len(s.m.Pieces) {
		return 0, fmt.Errorf("piece index %d out of range", index)
	}
	if blockSize < 1 {
		return 0, fmt.Errorf("block size %d is not positive", blockSize)
	}
	return int(s.m.Pieces[index].Length), nil
}

// AppendPartialBlock records one newly arrived block of piece index
// in its partial file, creating the file (with header) on first
// use. A file left by a run with a different block size is started
// over: its blocks do not line up with this grid. The caller must
// append each block at most once per assembly — duplicates would
// waste disk (LoadPartial tolerates them, last copy wins).
func (s *Store) AppendPartialBlock(index, blockSize, begin int, data []byte) error {
	pieceLen, err := s.checkPartialArgs(index, blockSize)
	if err != nil {
		return err
	}
	if begin < 0 || begin >= pieceLen || begin%blockSize != 0 {
		return fmt.Errorf("block begin %d does not line up with %d-byte blocks of piece %d (%d bytes)",
			begin, blockSize, index, pieceLen)
	}
	if want := blockLenAt(pieceLen, blockSize, begin); len(data) != want {
		return fmt.Errorf("block at %d of piece %d is %d bytes, want %d",
			begin, index, len(data), want)
	}
	if s.Has(index) {
		return fmt.Errorf("piece %d is already held whole", index)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	path := s.partialPath(index)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() < partialHeaderLen || !partialHeaderMatches(f, blockSize, pieceLen) {
		// New file, a torn header, or a grid from another run:
		// start over rather than append records nobody can read.
		if err := f.Truncate(0); err != nil {
			return err
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			return err
		}
		header := make([]byte, 0, partialHeaderLen)
		header = append(header, partialMagic...)
		header = binary.BigEndian.AppendUint32(header, uint32(blockSize))
		header = binary.BigEndian.AppendUint32(header, uint32(pieceLen))
		if _, err := f.Write(header); err != nil {
			return err
		}
	} else if _, err := f.Seek(0, io.SeekEnd); err != nil {
		return err
	}
	record := make([]byte, 0, partialRecordLen+len(data))
	record = binary.BigEndian.AppendUint32(record, uint32(begin))
	record = binary.BigEndian.AppendUint32(record, uint32(len(data)))
	record = append(record, data...)
	_, err = f.Write(record)
	return err
}

// partialHeaderMatches reports whether f starts with a header for
// exactly this grid. The file offset is left wherever the read
// ended; callers seek before writing.
func partialHeaderMatches(f *os.File, blockSize, pieceLen int) bool {
	header := make([]byte, partialHeaderLen)
	if _, err := f.ReadAt(header, 0); err != nil {
		return false
	}
	return bytes.Equal(header[:len(partialMagic)], partialMagic) &&
		int(binary.BigEndian.Uint32(header[8:])) == blockSize &&
		int(binary.BigEndian.Uint32(header[12:])) == pieceLen
}

// LoadPartial reads back the saved blocks for piece index. The
// second result is false when there is nothing usable to resume:
// no file, a file saved under a different block size, a corrupt
// file, or a piece that has since landed whole. Unusable files are
// deleted so they are not re-examined every run; that is safe
// because partial blocks are unverified by definition — discarding
// them costs a re-fetch, never correctness. A truncated final
// record (crash mid-append) is not corruption: the complete
// records before it still resume. A genuine I/O error is returned.
func (s *Store) LoadPartial(index, blockSize int) (*Partial, bool, error) {
	pieceLen, err := s.checkPartialArgs(index, blockSize)
	if err != nil {
		return nil, false, err
	}
	if s.Has(index) {
		s.DeletePartial(index)
		return nil, false, nil
	}
	raw, err := os.ReadFile(s.partialPath(index))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	p, ok, validLen := parsePartial(index, blockSize, pieceLen, raw)
	if !ok {
		s.DeletePartial(index)
		return nil, false, nil
	}
	if validLen < len(raw) {
		// Repair the torn tail: without this, the next append
		// would land after half a record and every later replay
		// would misalign. Best effort — if the truncate fails,
		// the resumed blocks above are still usable this run.
		os.Truncate(s.partialPath(index), int64(validLen))
	}
	return p, true, nil
}

// parsePartial replays the records in raw against the manifest
// piece and the requested grid. A header mismatch, an off-grid
// record, or a file larger than every block plus its record
// headers could explain means the file is not something
// AppendPartialBlock wrote for this piece — torn, tampered or
// stale — and the caller discards it. Running out of bytes
// mid-record is the expected crash signature and simply ends the
// replay; validLen then points past the last complete record so
// the caller can truncate the torn tail before future appends.
func parsePartial(index, blockSize, pieceLen int, raw []byte) (p *Partial, ok bool, validLen int) {
	if len(raw) < partialHeaderLen ||
		!bytes.Equal(raw[:len(partialMagic)], partialMagic) ||
		int(binary.BigEndian.Uint32(raw[8:])) != blockSize ||
		int(binary.BigEndian.Uint32(raw[12:])) != pieceLen {
		return nil, false, 0
	}
	nBlocks := blockGrid(pieceLen, blockSize)
	if len(raw) > partialHeaderLen+pieceLen+nBlocks*partialRecordLen {
		return nil, false, 0
	}
	p = &Partial{
		Index:     index,
		BlockSize: blockSize,
		Have:      make([]bool, nBlocks),
		Data:      make([]byte, pieceLen),
	}
	body := raw[partialHeaderLen:]
	validLen = partialHeaderLen
	for len(body) >= partialRecordLen {
		begin := int(binary.BigEndian.Uint32(body))
		length := int(binary.BigEndian.Uint32(body[4:]))
		if begin < 0 || begin >= pieceLen || begin%blockSize != 0 ||
			length != blockLenAt(pieceLen, blockSize, begin) {
			return nil, false, 0
		}
		if len(body) < partialRecordLen+length {
			break // truncated last record: crash mid-append
		}
		copy(p.Data[begin:], body[partialRecordLen:partialRecordLen+length])
		body = body[partialRecordLen+length:]
		validLen += partialRecordLen + length
		p.Have[begin/blockSize] = true
	}
	// A partial must be partial: no complete records means nothing
	// to resume, and a complete set should have gone through Put
	// (which deletes the file), so either way it is not usable.
	if got := p.Received(); got == 0 || got == nBlocks {
		return nil, false, 0
	}
	return p, true, validLen
}

// DeletePartial removes any saved partial for index. Missing files
// are fine; other errors are ignored by design — a stale partial is
// discarded by LoadPartial's checks, so failing to delete one is
// never a correctness problem.
func (s *Store) DeletePartial(index int) {
	os.Remove(s.partialPath(index))
}

// PartialIndexes lists the pieces that have a saved partial file, in
// order. It reports file presence only; LoadPartial decides whether
// a file is actually usable under a given block size.
func (s *Store) PartialIndexes() []int {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil
	}
	var out []int
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".partial") {
			continue
		}
		n, err := strconv.Atoi(strings.TrimSuffix(name, ".partial"))
		if err != nil || n < 0 || n >= len(s.m.Pieces) {
			continue
		}
		out = append(out, n)
	}
	sort.Ints(out)
	return out
}
