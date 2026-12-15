package store

import (
	"os"
	"path/filepath"
	"testing"
)

func writeStoreFile(t *testing.T, s *Store, name string, data []byte) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(s.Dir(), name), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAuditCompleteStoreIsHealthy(t *testing.T) {
	s, data := fixture(t)
	for i := 0; i < 4; i++ {
		if err := s.Put(i, piece(data, i)); err != nil {
			t.Fatal(err)
		}
	}
	// The cached manifest from a magnet download is a known file,
	// not an orphan.
	writeStoreFile(t, s, "manifest.json", []byte("{}"))
	rep, err := s.Audit()
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Complete() || !rep.Healthy() || rep.Held != 4 || rep.BytesHeld != 100 {
		t.Fatalf("report %+v", rep)
	}
	if rep.Percent() != 100 || len(rep.Missing) != 0 || len(rep.Orphans) != 0 {
		t.Fatalf("report %+v", rep)
	}
}

func TestAuditClassifiesDamage(t *testing.T) {
	s, data := fixture(t)
	if err := s.Put(0, piece(data, 0)); err != nil {
		t.Fatal(err)
	}
	// Piece 1: half-fetched, one 16-byte block saved, then a torn
	// tail as if the process died mid-append.
	if err := s.AppendPartialBlock(1, 16, 0, piece(data, 1)[:16]); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(s.Dir(), "000001.partial"), os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	f.Write([]byte{0, 0, 0})
	f.Close()
	// Piece 2: present but corrupt (same size, wrong bytes) — the
	// case presence-based Has() cannot see.
	writeStoreFile(t, s, "000002.piece", make([]byte, 32))
	// Piece 3: simply missing. Plus store-directory clutter.
	writeStoreFile(t, s, "notes.txt", []byte("mine"))
	writeStoreFile(t, s, "000099.piece", []byte("other swarm"))
	writeStoreFile(t, s, "1.piece", []byte("non-canonical"))
	writeStoreFile(t, s, ".put-123456", []byte("half a put"))

	rep, err := s.Audit()
	if err != nil {
		t.Fatal(err)
	}
	if rep.Held != 1 || rep.BytesHeld != 32 || rep.Complete() || rep.Healthy() {
		t.Fatalf("report %+v", rep)
	}
	if len(rep.Missing) != 2 || rep.Missing[0] != 1 || rep.Missing[1] != 3 {
		t.Fatalf("missing %v", rep.Missing)
	}
	if len(rep.Corrupt) != 1 || rep.Corrupt[0].Index != 2 || rep.Corrupt[0].Reason != "hash mismatch" {
		t.Fatalf("corrupt %+v", rep.Corrupt)
	}
	if len(rep.Partials) != 1 {
		t.Fatalf("partials %+v", rep.Partials)
	}
	pa := rep.Partials[0]
	if !pa.Usable || pa.Stale || pa.BlockSize != 16 || pa.Blocks != 1 || pa.TotalBlocks != 2 || !pa.TornTail {
		t.Fatalf("partial %+v", pa)
	}
	if len(rep.TempFiles) != 1 || rep.TempFiles[0] != ".put-123456" {
		t.Fatalf("temp %v", rep.TempFiles)
	}
	if len(rep.Orphans) != 3 {
		t.Fatalf("orphans %v", rep.Orphans)
	}
	// Audit is read-only: the corrupt piece and torn partial are
	// exactly as they were.
	if !s.Has(2) {
		t.Fatal("audit removed the corrupt piece")
	}
	info, err := os.Stat(filepath.Join(s.Dir(), "000001.partial"))
	if err != nil || info.Size() != pa.ValidBytes+3 {
		t.Fatalf("audit modified partial: size %v err %v", info, err)
	}
}

func TestAuditStaleAndUnusablePartials(t *testing.T) {
	s, data := fixture(t)
	if err := s.Put(0, piece(data, 0)); err != nil {
		t.Fatal(err)
	}
	writeStoreFile(t, s, "000000.partial", []byte("leftover"))
	writeStoreFile(t, s, "000001.partial", []byte("not a partial at all........"))
	// Truncated piece file: size reason, not hash.
	writeStoreFile(t, s, "000002.piece", []byte("short"))
	rep, err := s.Audit()
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Partials) != 2 || !rep.Partials[0].Stale || rep.Partials[0].Usable {
		t.Fatalf("partials %+v", rep.Partials)
	}
	if rep.Partials[1].Usable || rep.Partials[1].Reason == "" {
		t.Fatalf("partials %+v", rep.Partials)
	}
	if len(rep.Corrupt) != 1 || rep.Corrupt[0].Index != 2 {
		t.Fatalf("corrupt %+v", rep.Corrupt)
	}
	if rep.Healthy() {
		t.Fatal("damaged store reported healthy")
	}
}

func TestRepairRemovesOnlyProvenBad(t *testing.T) {
	s, data := fixture(t)
	if err := s.Put(0, piece(data, 0)); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendPartialBlock(1, 16, 0, piece(data, 1)[:16]); err != nil {
		t.Fatal(err)
	}
	f, _ := os.OpenFile(filepath.Join(s.Dir(), "000001.partial"), os.O_APPEND|os.O_WRONLY, 0o600)
	f.Write([]byte{9, 9})
	f.Close()
	writeStoreFile(t, s, "000002.piece", make([]byte, 32)) // corrupt
	writeStoreFile(t, s, "000003.partial", []byte("junk junk junk junk"))
	writeStoreFile(t, s, ".put-999", []byte("temp"))
	writeStoreFile(t, s, "keep.me", []byte("orphan"))

	_, res, err := s.Repair()
	if err != nil {
		t.Fatal(err)
	}
	if len(res.RemovedCorrupt) != 1 || res.RemovedCorrupt[0] != 2 {
		t.Fatalf("removed corrupt %v", res.RemovedCorrupt)
	}
	if len(res.RemovedPartials) != 1 || res.RemovedPartials[0] != 3 {
		t.Fatalf("removed partials %v", res.RemovedPartials)
	}
	if len(res.TruncatedPartials) != 1 || res.TruncatedPartials[0] != 1 {
		t.Fatalf("truncated %v", res.TruncatedPartials)
	}
	if len(res.RemovedTempFiles) != 1 {
		t.Fatalf("removed temp %v", res.RemovedTempFiles)
	}
	// The orphan is not ours to delete, and the usable partial
	// still resumes after its torn tail was truncated.
	if _, err := os.Stat(filepath.Join(s.Dir(), "keep.me")); err != nil {
		t.Fatal("repair deleted an orphan file")
	}
	p, ok, err := s.LoadPartial(1, 16)
	if err != nil || !ok || p.Received() != 1 {
		t.Fatalf("partial after repair: ok %v err %v p %+v", ok, err, p)
	}
	rep, err := s.Audit()
	if err != nil {
		t.Fatal(err)
	}
	if !rep.Healthy() {
		t.Fatalf("store still unhealthy after repair: %+v", rep)
	}
	// The corrupt piece is now plainly missing, so a download
	// re-fetches it instead of trusting its presence.
	found := false
	for _, idx := range rep.Missing {
		if idx == 2 {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing %v does not include repaired piece 2", rep.Missing)
	}
	// Repairing a healthy store is a no-op.
	_, res, err = s.Repair()
	if err != nil {
		t.Fatal(err)
	}
	if len(res.RemovedCorrupt)+len(res.RemovedPartials)+len(res.TruncatedPartials)+len(res.RemovedTempFiles) != 0 {
		t.Fatalf("second repair removed things: %+v", res)
	}
}

func TestAuditMalformedPartialHeaders(t *testing.T) {
	cases := map[string][]byte{
		"empty":          {},
		"bad magic":      []byte("XXXXXXXX\x00\x00\x00\x10\x00\x00\x00\x20"),
		"zero blocksize": append(append([]byte{}, partialMagic...), 0, 0, 0, 0, 0, 0, 0, 32),
		"wrong piecelen": append(append([]byte{}, partialMagic...), 0, 0, 0, 16, 0, 0, 0, 99),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			s, _ := fixture(t)
			writeStoreFile(t, s, "000001.partial", raw)
			rep, err := s.Audit()
			if err != nil {
				t.Fatal(err)
			}
			if len(rep.Partials) != 1 || rep.Partials[0].Usable || rep.Partials[0].Reason == "" {
				t.Fatalf("partials %+v", rep.Partials)
			}
			if rep.Healthy() {
				t.Fatal("malformed partial reported healthy")
			}
		})
	}
}

func TestAuditDirectoryPieceAndEmptyManifest(t *testing.T) {
	s, _ := fixture(t)
	if err := os.Mkdir(filepath.Join(s.Dir(), "000000.piece"), 0o755); err != nil {
		t.Fatal(err)
	}
	rep, err := s.Audit()
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Corrupt) != 1 || rep.Corrupt[0].Reason != "not a regular file" {
		t.Fatalf("corrupt %+v", rep.Corrupt)
	}

	// A zero-byte file has no pieces: trivially complete, 100%.
	empty := &AuditReport{TotalPieces: 0}
	if !empty.Complete() || empty.Percent() != 100 {
		t.Fatalf("empty report complete %v percent %v", empty.Complete(), empty.Percent())
	}
}
