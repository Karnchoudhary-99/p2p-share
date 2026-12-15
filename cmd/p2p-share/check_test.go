package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
	"github.com/Karnchoudhary-99/p2p-share/internal/store"
)

// checkFixture builds a 4-piece manifest and a store holding piece 0,
// with piece 1 corrupt on disk.
func checkFixture(t *testing.T) (man, storeDir string, data []byte) {
	t.Helper()
	dir := t.TempDir()
	data = bytes.Repeat([]byte("0123456789"), 10) // 100 bytes
	src := filepath.Join(dir, "data.bin")
	os.WriteFile(src, data, 0o644)
	man = filepath.Join(dir, "data.manifest.json")
	var out bytes.Buffer
	if err := run([]string{"manifest", "-piece-size", "32", "-o", man, src}, &out); err != nil {
		t.Fatal(err)
	}
	m, err := manifest.Load(man)
	if err != nil {
		t.Fatal(err)
	}
	storeDir = filepath.Join(dir, "pieces")
	st, err := store.Open(storeDir, m)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Put(0, data[:32]); err != nil {
		t.Fatal(err)
	}
	// Silent corruption: right size, wrong bytes.
	os.WriteFile(filepath.Join(storeDir, "000001.piece"), make([]byte, 32), 0o600)
	return man, storeDir, data
}

func TestCheckReportsDamageAndExitsNonZero(t *testing.T) {
	man, storeDir, _ := checkFixture(t)
	var out bytes.Buffer
	err := run([]string{"check", "-dir", storeDir, man}, &out)
	if err == nil {
		t.Fatal("damaged store checked ok")
	}
	for _, want := range []string{"1/4 pieces verified", "corrupt: piece 1 (hash mismatch)", "missing: 2 pieces [2 3]", "damaged"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output missing %q:\n%s", want, out.String())
		}
	}
	// Without -repair nothing is removed.
	if _, err := os.Stat(filepath.Join(storeDir, "000001.piece")); err != nil {
		t.Fatal("check without -repair removed the corrupt piece")
	}
}

func TestCheckRepairFixesAndRechecks(t *testing.T) {
	man, storeDir, _ := checkFixture(t)
	var out bytes.Buffer
	if err := run([]string{"check", "-repair", "-dir", storeDir, man}, &out); err != nil {
		t.Fatalf("repair failed: %v\n%s", err, out.String())
	}
	for _, want := range []string{"repair: removed corrupt piece 1", "after repair: 1/4 pieces verified"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output missing %q:\n%s", want, out.String())
		}
	}
	if _, err := os.Stat(filepath.Join(storeDir, "000001.piece")); !os.IsNotExist(err) {
		t.Fatal("corrupt piece still present after repair")
	}
	// Now incomplete but undamaged: progress report, exit 0.
	out.Reset()
	if err := run([]string{"check", "-dir", storeDir, man}, &out); err != nil {
		t.Fatalf("healthy incomplete store failed check: %v", err)
	}
	if !strings.Contains(out.String(), "ok: store undamaged, download incomplete") {
		t.Fatalf("output:\n%s", out.String())
	}
}

func TestCheckJSON(t *testing.T) {
	man, storeDir, _ := checkFixture(t)
	var out bytes.Buffer
	if err := run([]string{"check", "-json", "-repair", "-dir", storeDir, man}, &out); err != nil {
		t.Fatalf("json repair: %v", err)
	}
	var decoded struct {
		Audit struct {
			Held    int `json:"held"`
			Corrupt []struct {
				Index int `json:"index"`
			} `json:"corrupt"`
		} `json:"audit"`
		Repair struct {
			RemovedCorrupt []int `json:"removed_corrupt"`
		} `json:"repair"`
		After struct {
			Held    int   `json:"held"`
			Missing []int `json:"missing"`
		} `json:"after"`
	}
	if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
		t.Fatalf("bad json: %v\n%s", err, out.String())
	}
	if decoded.Audit.Held != 1 || len(decoded.Audit.Corrupt) != 1 || decoded.Audit.Corrupt[0].Index != 1 {
		t.Fatalf("audit %+v", decoded.Audit)
	}
	if len(decoded.Repair.RemovedCorrupt) != 1 || decoded.After.Held != 1 || len(decoded.After.Missing) != 3 {
		t.Fatalf("repair %+v after %+v", decoded.Repair, decoded.After)
	}
}

func TestCheckMissingStoreIsZeroPercent(t *testing.T) {
	man, storeDir, _ := checkFixture(t)
	absent := filepath.Join(filepath.Dir(storeDir), "never-created")
	var out bytes.Buffer
	if err := run([]string{"check", "-dir", absent, man}, &out); err != nil {
		t.Fatalf("absent store failed check: %v", err)
	}
	if !strings.Contains(out.String(), "0/4 pieces verified") {
		t.Fatalf("output:\n%s", out.String())
	}
	// Checking must not create the store as a side effect.
	if _, err := os.Stat(absent); !os.IsNotExist(err) {
		t.Fatal("check created the absent store directory")
	}
}

func TestGetAssemblyFailureHintsAtCheckRepair(t *testing.T) {
	man, storeDir, data := checkFixture(t)
	// Fill the rest of the store so get believes it is complete by
	// presence, while piece 1 stays corrupt on disk.
	m, err := manifest.Load(man)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(storeDir, m)
	if err != nil {
		t.Fatal(err)
	}
	for i := 2; i < 4; i++ {
		end := (i + 1) * 32
		if end > len(data) {
			end = len(data)
		}
		if err := st.Put(i, data[i*32:end]); err != nil {
			t.Fatal(err)
		}
	}
	var out bytes.Buffer
	err = run([]string{"get", "-dir", storeDir, "-o", filepath.Join(t.TempDir(), "out.bin"), man}, &out)
	if err == nil {
		t.Fatal("get assembled from a corrupt store")
	}
	if !strings.Contains(err.Error(), "check -repair") {
		t.Fatalf("error does not hint at check -repair: %v", err)
	}
}
