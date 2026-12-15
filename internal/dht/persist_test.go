package dht

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSaveLoadContactsRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "known.json")
	contacts := []Contact{contact(3, 7503), contact(1, 7501), contact(2, 7502)}
	if err := SaveContacts(path, contacts); err != nil {
		t.Fatal(err)
	}
	got, err := LoadContacts(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 {
		t.Fatalf("loaded %d contacts", len(got))
	}
	// Saved sorted by ID regardless of input order.
	for i, want := range []byte{1, 2, 3} {
		if got[i].ID != contact(want, 0).ID {
			t.Fatalf("loaded[%d] = %v", i, got[i])
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("known-nodes file mode %v, want 0600", info.Mode().Perm())
	}
	// Overwriting replaces, and an empty list round-trips empty.
	if err := SaveContacts(path, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := LoadContacts(path); err != nil || len(got) != 0 {
		t.Fatalf("empty round trip: %v %v", got, err)
	}
}

func TestLoadContactsMissingFile(t *testing.T) {
	_, err := LoadContacts(filepath.Join(t.TempDir(), "nope.json"))
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing file error = %v, want ErrNotExist", err)
	}
}

func TestLoadContactsRejectsMalformed(t *testing.T) {
	id1 := contact(1, 0).ID.String()
	id2 := contact(2, 0).ID.String()
	cases := map[string]string{
		"not json":         `hello`,
		"trailing data":    `{"version":1,"contacts":[]} {"version":1}`,
		"unknown field":    `{"version":1,"contacts":[],"extra":true}`,
		"wrong version":    `{"version":2,"contacts":[]}`,
		"bad saved_at":     `{"version":1,"saved_at":"yesterday","contacts":[]}`,
		"bad id":           fmt.Sprintf(`{"version":1,"contacts":[{"id":"zz","addr":"127.0.0.1:1"}]}`),
		"zero id":          fmt.Sprintf(`{"version":1,"contacts":[{"id":%q,"addr":"127.0.0.1:1"}]}`, ID{}.String()),
		"bad addr":         fmt.Sprintf(`{"version":1,"contacts":[{"id":%q,"addr":"no-port"}]}`, id1),
		"duplicate id":     fmt.Sprintf(`{"version":1,"contacts":[{"id":%q,"addr":"127.0.0.1:1"},{"id":%q,"addr":"127.0.0.1:2"}]}`, id1, id1),
		"duplicate addr":   fmt.Sprintf(`{"version":1,"contacts":[{"id":%q,"addr":"127.0.0.1:1"},{"id":%q,"addr":"127.0.0.1:1"}]}`, id1, id2),
		"unknown contact":  fmt.Sprintf(`{"version":1,"contacts":[{"id":%q,"addr":"127.0.0.1:1","note":"x"}]}`, id1),
		"contacts not arr": `{"version":1,"contacts":{}}`,
	}
	for name, body := range cases {
		path := filepath.Join(t.TempDir(), "known.json")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if got, err := LoadContacts(path); err == nil {
			t.Errorf("%s: loaded %v, want error", name, got)
		}
	}
	// Over the byte cap is rejected before decoding.
	path := filepath.Join(t.TempDir(), "big.json")
	if err := os.WriteFile(path, []byte(strings.Repeat(" ", maxKnownNodesBytes+1)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadContacts(path); err == nil {
		t.Error("oversized file loaded")
	}
}

func TestSaveContactsRejectsInvalid(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known.json")
	for name, contacts := range map[string][]Contact{
		"zero id":        {{ID: ID{}, Addr: "127.0.0.1:1"}},
		"bad addr":       {contact(1, 0)},
		"duplicate id":   {contact(1, 7601), contact(1, 7602)},
		"duplicate addr": {contact(1, 7601), contact(2, 7601)},
	} {
		if err := SaveContacts(path, contacts); err == nil {
			t.Errorf("%s: saved, want error", name)
		}
		if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s: file written despite error", name)
		}
	}
}

func TestNodeLoadKnownNodesAreStaleHints(t *testing.T) {
	node := listenTestNode(t)
	path := filepath.Join(t.TempDir(), "known.json")
	// Include the node's own ID: it must be skipped, not error.
	contacts := []Contact{
		{ID: node.ID(), Addr: "127.0.0.1:7701"},
		contact(9, 7709),
		contact(10, 7710),
	}
	if err := SaveContacts(path, contacts); err != nil {
		t.Fatal(err)
	}
	added, err := node.LoadKnownNodes(path)
	if err != nil {
		t.Fatal(err)
	}
	if added != 2 || node.Routing().Len() != 2 {
		t.Fatalf("added %d, table %d, want 2/2", added, node.Routing().Len())
	}
	// Loaded contacts are unverified: stale against any cutoff,
	// so refresh will ping them before they are trusted.
	if stale := node.Routing().Stale(time.Now()); len(stale) != 2 {
		t.Fatalf("loaded contacts not stale: %v", stale)
	}
	// Saving the node back out round-trips the admitted contacts.
	out := filepath.Join(t.TempDir(), "known2.json")
	if err := node.SaveKnownNodes(out); err != nil {
		t.Fatal(err)
	}
	got, err := LoadContacts(out)
	if err != nil || len(got) != 2 {
		t.Fatalf("saved back %v, %v", got, err)
	}
}
