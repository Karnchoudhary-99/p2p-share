package store

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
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

// Store audit: Has/Count/Missing answer from file presence alone, so
// a piece file corrupted on disk (bit rot, a truncated copy of the
// store directory, another program writing into it) still counts as
// held — a download then believes it is complete and only fails at
// assembly time, and a seeder discovers the damage one peer request
// at a time. Audit is the explicit deep check: every piece file is
// re-hashed (streamed, so a piece larger than the wire cap costs no
// large allocation), every partial is replayed against its own
// header grid, and anything in the directory the store does not
// recognise is named. Audit never modifies anything; Repair removes
// exactly the files Audit proved bad — corrupt pieces, stale or
// unusable partials, leftover Put temp files — and nothing else.
// Orphan files are reported but never deleted: they are not ours to
// judge. Missing pieces are normal (an interrupted download), not
// damage, so they do not make a store unhealthy.

// CorruptPiece is one piece file that exists but does not verify.
type CorruptPiece struct {
	Index  int    `json:"index"`
	Reason string `json:"reason"`
}

// PartialAudit describes one saved partial-piece file.
type PartialAudit struct {
	Index int `json:"index"`
	// Usable means LoadPartial would resume from this file under
	// the block size recorded in its own header.
	Usable bool `json:"usable"`
	// Stale means the piece already landed whole, so the partial
	// can never be used again.
	Stale bool `json:"stale,omitempty"`
	// BlockSize is the grid recorded in the header (0 when the
	// header itself is unreadable).
	BlockSize int `json:"block_size,omitempty"`
	// Blocks/TotalBlocks count complete block records replayed.
	Blocks      int `json:"blocks,omitempty"`
	TotalBlocks int `json:"total_blocks,omitempty"`
	// TornTail means the file ends mid-record (crash during
	// append). The complete records still resume; Repair
	// truncates the tail so future appends stay aligned.
	TornTail bool `json:"torn_tail,omitempty"`
	// ValidBytes is the length of the well-formed prefix.
	ValidBytes int64 `json:"valid_bytes,omitempty"`
	// Reason explains an unusable or stale partial.
	Reason string `json:"reason,omitempty"`
}

// AuditReport is the result of Audit. Slice fields are always
// non-nil so JSON renders [] rather than null.
type AuditReport struct {
	Dir         string         `json:"dir"`
	TotalPieces int            `json:"total_pieces"`
	Held        int            `json:"held"` // pieces present AND hash-verified
	BytesHeld   int64          `json:"bytes_held"`
	Missing     []int          `json:"missing"`
	Corrupt     []CorruptPiece `json:"corrupt"`
	Partials    []PartialAudit `json:"partials"`
	TempFiles   []string       `json:"temp_files"`
	Orphans     []string       `json:"orphans"`
}

// Complete reports whether every piece is held and verified.
func (r *AuditReport) Complete() bool {
	return r.Held == r.TotalPieces && len(r.Corrupt) == 0
}

// Healthy reports whether the store needs no repair: no corrupt
// pieces, no stale/unusable partials, no leftover temp files.
// Missing pieces and orphan files do not affect health.
func (r *AuditReport) Healthy() bool {
	if len(r.Corrupt) > 0 || len(r.TempFiles) > 0 {
		return false
	}
	for _, p := range r.Partials {
		if !p.Usable {
			return false
		}
	}
	return true
}

// Percent is verified progress toward the whole manifest, 0-100.
// An empty manifest (zero-byte file) is trivially complete.
func (r *AuditReport) Percent() float64 {
	if r.TotalPieces == 0 {
		return 100
	}
	return 100 * float64(r.Held) / float64(r.TotalPieces)
}

// Audit deep-checks the store directory against the manifest. It is
// read-only. A genuine I/O error reading the directory itself is
// returned; per-file problems are reported in the result instead.
func (s *Store) Audit() (*AuditReport, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	rep := &AuditReport{
		Dir:         s.dir,
		TotalPieces: len(s.m.Pieces),
		Missing:     []int{},
		Corrupt:     []CorruptPiece{},
		Partials:    []PartialAudit{},
		TempFiles:   []string{},
		Orphans:     []string{},
	}
	present := make(map[int]bool)
	partialNames := []string{}
	for _, e := range entries {
		name := e.Name()
		switch {
		case name == "manifest.json":
			// Cached manifest from a magnet download; known file.
		case strings.HasPrefix(name, ".put-"):
			rep.TempFiles = append(rep.TempFiles, name)
		case isIndexedName(name, ".piece", len(s.m.Pieces)):
			idx, _ := strconv.Atoi(strings.TrimSuffix(name, ".piece"))
			present[idx] = true
		case isIndexedName(name, ".partial", len(s.m.Pieces)):
			partialNames = append(partialNames, name)
		default:
			rep.Orphans = append(rep.Orphans, name)
		}
	}
	for i, p := range s.m.Pieces {
		if !present[i] {
			rep.Missing = append(rep.Missing, i)
			continue
		}
		if reason := s.verifyPieceFile(i); reason != "" {
			rep.Corrupt = append(rep.Corrupt, CorruptPiece{Index: i, Reason: reason})
			continue
		}
		rep.Held++
		rep.BytesHeld += p.Length
	}
	sort.Strings(partialNames)
	for _, name := range partialNames {
		idx, _ := strconv.Atoi(strings.TrimSuffix(name, ".partial"))
		rep.Partials = append(rep.Partials, s.auditPartial(idx, present[idx]))
	}
	sort.Strings(rep.TempFiles)
	sort.Strings(rep.Orphans)
	return rep, nil
}

// isIndexedName reports whether name is exactly the canonical
// "%06d<suffix>" store filename for an in-range index. A piece file
// for an index this manifest does not have (or a non-canonical
// spelling like "1.piece") is an orphan, not a held piece.
func isIndexedName(name, suffix string, total int) bool {
	if !strings.HasSuffix(name, suffix) {
		return false
	}
	stem := strings.TrimSuffix(name, suffix)
	idx, err := strconv.Atoi(stem)
	if err != nil || idx < 0 || idx >= total {
		return false
	}
	return stem == fmt.Sprintf("%06d", idx)
}

// verifyPieceFile streams piece index through SHA-256 and returns ""
// when it verifies, or a short reason when it does not. Streaming
// keeps audit memory flat even for pieces over the wire payload cap.
func (s *Store) verifyPieceFile(index int) string {
	p := s.m.Pieces[index]
	f, err := os.Open(s.piecePath(index))
	if err != nil {
		return "unreadable: " + err.Error()
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "unreadable: " + err.Error()
	}
	if !info.Mode().IsRegular() {
		return "not a regular file"
	}
	if info.Size() != p.Length {
		return fmt.Sprintf("size is %d bytes, manifest piece is %d", info.Size(), p.Length)
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "unreadable: " + err.Error()
	}
	if hex.EncodeToString(h.Sum(nil)) != p.SHA256 {
		return "hash mismatch"
	}
	s.markVerified(index)
	return ""
}

// auditPartial replays one partial file against the grid recorded in
// its own header, without modifying it (unlike LoadPartial, which
// deletes unusable files and truncates torn tails).
func (s *Store) auditPartial(index int, piecePresent bool) PartialAudit {
	pa := PartialAudit{Index: index}
	pieceLen := int(s.m.Pieces[index].Length)
	if piecePresent {
		pa.Stale = true
		pa.Reason = "piece already held whole"
		return pa
	}
	// Cap the read: even at a 1-byte block size a genuine partial
	// is header + piece bytes + one record header per block. A
	// larger file is not something AppendPartialBlock wrote, and
	// reading it whole could exhaust memory.
	maxSize := int64(partialHeaderLen + pieceLen + pieceLen*partialRecordLen)
	f, err := os.Open(s.partialPath(index))
	if err != nil {
		pa.Reason = "unreadable: " + err.Error()
		return pa
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxSize+1))
	if err != nil {
		pa.Reason = "unreadable: " + err.Error()
		return pa
	}
	if int64(len(raw)) > maxSize {
		pa.Reason = "larger than any genuine partial for this piece"
		return pa
	}
	if len(raw) < partialHeaderLen || !bytes.Equal(raw[:len(partialMagic)], partialMagic) {
		pa.Reason = "bad header"
		return pa
	}
	blockSize := int(binary.BigEndian.Uint32(raw[8:]))
	if int(binary.BigEndian.Uint32(raw[12:])) != pieceLen {
		pa.Reason = "header piece length does not match manifest"
		return pa
	}
	if blockSize < 1 {
		pa.Reason = "header block size is not positive"
		return pa
	}
	pa.BlockSize = blockSize
	pa.TotalBlocks = blockGrid(pieceLen, blockSize)
	p, ok, validLen := parsePartial(index, blockSize, pieceLen, raw)
	if !ok {
		pa.Reason = "records do not replay cleanly"
		return pa
	}
	pa.Usable = true
	pa.Blocks = p.Received()
	pa.ValidBytes = int64(validLen)
	pa.TornTail = validLen < len(raw)
	return pa
}

// RepairResult lists what Repair removed or fixed.
type RepairResult struct {
	RemovedCorrupt    []int    `json:"removed_corrupt"`
	RemovedPartials   []int    `json:"removed_partials"`
	TruncatedPartials []int    `json:"truncated_partials"`
	RemovedTempFiles  []string `json:"removed_temp_files"`
}

// Repair audits the store and removes exactly what the audit proved
// bad: corrupt piece files (so the next download re-fetches them
// instead of trusting presence), stale/unusable partials, and
// leftover Put temp files. Torn tails on usable partials are
// truncated in place. Orphan files and missing pieces are left
// alone. It returns the pre-repair audit and what was done; callers
// re-audit to show the resulting state.
func (s *Store) Repair() (*AuditReport, *RepairResult, error) {
	// Hold mu across audit + removal so a concurrent Put cannot be
	// mid-write (its temp file visible) while repair decides that
	// temp file is leftover garbage.
	s.mu.Lock()
	defer s.mu.Unlock()
	rep, err := s.Audit()
	if err != nil {
		return nil, nil, err
	}
	res := &RepairResult{
		RemovedCorrupt:    []int{},
		RemovedPartials:   []int{},
		TruncatedPartials: []int{},
		RemovedTempFiles:  []string{},
	}
	for _, c := range rep.Corrupt {
		if err := os.Remove(s.piecePath(c.Index)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return rep, res, fmt.Errorf("remove corrupt piece %d: %w", c.Index, err)
		}
		s.vmu.Lock()
		delete(s.verified, c.Index)
		s.vmu.Unlock()
		res.RemovedCorrupt = append(res.RemovedCorrupt, c.Index)
	}
	for _, p := range rep.Partials {
		switch {
		case !p.Usable:
			if err := os.Remove(s.partialPath(p.Index)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return rep, res, fmt.Errorf("remove partial %d: %w", p.Index, err)
			}
			res.RemovedPartials = append(res.RemovedPartials, p.Index)
		case p.TornTail:
			if err := os.Truncate(s.partialPath(p.Index), p.ValidBytes); err != nil {
				return rep, res, fmt.Errorf("truncate partial %d: %w", p.Index, err)
			}
			res.TruncatedPartials = append(res.TruncatedPartials, p.Index)
		}
	}
	for _, name := range rep.TempFiles {
		if err := os.Remove(filepath.Join(s.dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return rep, res, fmt.Errorf("remove temp file %s: %w", name, err)
		}
		res.RemovedTempFiles = append(res.RemovedTempFiles, name)
	}
	return rep, res, nil
}
