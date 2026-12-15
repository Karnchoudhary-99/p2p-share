package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Karnchoudhary-99/p2p-share/internal/manifest"
	"github.com/Karnchoudhary-99/p2p-share/internal/store"
)

// A get whose piece store already holds persisted blocks from an
// interrupted run resumes mid-piece and says so; -no-partial-resume
// fetches every block again.
func TestGetResumesPartialBlocks(t *testing.T) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("block-by-block!"), 20000) // 300000 bytes
	src := filepath.Join(dir, "hello.txt")
	os.WriteFile(src, data, 0o644)
	man := filepath.Join(dir, "hello.manifest.json")
	var out bytes.Buffer
	if err := run([]string{"manifest", "-piece-size", "262144", "-o", man, src}, &out); err != nil {
		t.Fatal(err)
	}
	_, addr, cancel := startSeeder(t, dir, src, man)
	defer cancel()

	seed := func(piecesDir string) {
		m, err := manifest.Load(man)
		if err != nil {
			t.Fatal(err)
		}
		st, err := store.Open(piecesDir, m)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 6; i++ {
			begin := i * 16 * 1024
			if err := st.AppendPartialBlock(0, 16*1024, begin, data[begin:begin+16*1024]); err != nil {
				t.Fatal(err)
			}
		}
	}

	pieces := filepath.Join(dir, "pieces")
	seed(pieces)
	out.Reset()
	dest := filepath.Join(dir, "got.txt")
	err := run([]string{"get", "-peer", addr, "-block-size", "16KiB",
		"-dir", pieces, "-o", dest, man}, &out)
	if err != nil {
		t.Fatalf("resume get: %v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "partial resume: 6 block(s) reused") {
		t.Fatalf("output does not report resumed blocks:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "blocks: 13 received") {
		t.Fatalf("output does not report only the missing blocks:\n%s", out.String())
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("downloaded file mismatch: %v", err)
	}

	pieces2 := filepath.Join(dir, "pieces2")
	seed(pieces2)
	out.Reset()
	dest2 := filepath.Join(dir, "got2.txt")
	err = run([]string{"get", "-peer", addr, "-block-size", "16KiB",
		"-no-partial-resume", "-dir", pieces2, "-o", dest2, man}, &out)
	if err != nil {
		t.Fatalf("no-partial-resume get: %v\n%s", err, out.String())
	}
	if strings.Contains(out.String(), "partial resume:") {
		t.Fatalf("no-partial-resume output reports resume:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "blocks: 19 received") {
		t.Fatalf("no-partial-resume did not fetch every block:\n%s", out.String())
	}
	got, err = os.ReadFile(dest2)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("no-partial-resume file mismatch: %v", err)
	}
}
