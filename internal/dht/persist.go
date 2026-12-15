package dht

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// Known-nodes persistence: a node that restarts should not need a
// bootstrap address typed in again if it already knew reachable
// nodes last time. The routing table's contacts are saved to a
// small JSON file and loaded back as unverified hints — stale by
// construction (see RoutingTable.addSeen), so refresh pings them
// before anything trusts them, and a file full of dead or hostile
// addresses costs a few failed pings, nothing more. Piece hashes
// remain the trust anchor, exactly as with live DHT answers.
//
// The file is untrusted input like every other DHT surface: it is
// size-capped, decoded strictly (unknown fields and trailing data
// rejected), and every contact is validated whole before any of
// them is returned — a half-valid file loads nothing.

const (
	// knownNodesVersion is the on-disk format version. A file
	// from a newer format is rejected rather than misread.
	knownNodesVersion = 1
	// MaxKnownNodes caps a saved/loaded contact list at a full
	// routing table: 256 buckets of BucketSize.
	MaxKnownNodes = IDSize * 8 * BucketSize
	// maxKnownNodesBytes caps the file size before decoding, so a
	// hostile or corrupt file cannot make a node allocate freely.
	maxKnownNodesBytes = 1 << 20
)

type knownNode struct {
	ID   string `json:"id"`
	Addr string `json:"addr"`
}

type knownNodesFile struct {
	Version  int         `json:"version"`
	SavedAt  string      `json:"saved_at,omitempty"`
	Contacts []knownNode `json:"contacts"`
}

// SaveContacts writes contacts to path atomically (temp file in
// the same directory, then rename), creating parent directories.
// Contacts are validated, deduplicated by ID and address, and
// sorted by ID, so saving the same table twice yields the same
// bytes apart from the timestamp. An empty list saves an empty
// file, which loads back as no contacts.
func SaveContacts(path string, contacts []Contact) error {
	if len(contacts) > MaxKnownNodes {
		return fmt.Errorf("known nodes: %d contacts exceeds cap %d", len(contacts), MaxKnownNodes)
	}
	sorted := append([]Contact(nil), contacts...)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].ID.String() < sorted[j].ID.String()
	})
	file := knownNodesFile{
		Version:  knownNodesVersion,
		SavedAt:  time.Now().UTC().Format(time.RFC3339),
		Contacts: make([]knownNode, 0, len(sorted)),
	}
	seenID := make(map[ID]bool, len(sorted))
	seenAddr := make(map[string]bool, len(sorted))
	for _, c := range sorted {
		if c.ID.IsZero() {
			return fmt.Errorf("known nodes: contact at %q has a zero ID", c.Addr)
		}
		if err := ValidateAddr(c.Addr); err != nil {
			return fmt.Errorf("known nodes: %w", err)
		}
		if seenID[c.ID] {
			return fmt.Errorf("known nodes: duplicate ID %s", c.ID)
		}
		if seenAddr[c.Addr] {
			return fmt.Errorf("known nodes: duplicate address %q", c.Addr)
		}
		seenID[c.ID] = true
		seenAddr[c.Addr] = true
		file.Contacts = append(file.Contacts, knownNode{ID: c.ID.String(), Addr: c.Addr})
	}
	raw, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("known nodes: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".known-nodes-*")
	if err != nil {
		return fmt.Errorf("known nodes: %w", err)
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName) // no-op once renamed
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return fmt.Errorf("known nodes: %w", err)
	}
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return fmt.Errorf("known nodes: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("known nodes: %w", err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("known nodes: %w", err)
	}
	return nil
}

// LoadContacts reads a file written by SaveContacts. A missing
// file returns an error wrapping fs.ErrNotExist, so first runs
// can tell "nothing saved yet" from "saved file is broken".
// Anything malformed — wrong version, unknown fields, trailing
// data, duplicate or invalid contacts, over the caps — is an
// error and loads nothing.
func LoadContacts(path string) ([]Contact, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("known nodes: %w", err)
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxKnownNodesBytes+1))
	if err != nil {
		return nil, fmt.Errorf("known nodes: %w", err)
	}
	if len(raw) > maxKnownNodesBytes {
		return nil, fmt.Errorf("known nodes: file exceeds %d bytes", maxKnownNodesBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var file knownNodesFile
	if err := dec.Decode(&file); err != nil {
		return nil, fmt.Errorf("known nodes: %w", err)
	}
	if dec.More() {
		return nil, fmt.Errorf("known nodes: trailing data after JSON object")
	}
	if file.Version != knownNodesVersion {
		return nil, fmt.Errorf("known nodes: unsupported version %d", file.Version)
	}
	if file.SavedAt != "" {
		if _, err := time.Parse(time.RFC3339, file.SavedAt); err != nil {
			return nil, fmt.Errorf("known nodes: bad saved_at: %w", err)
		}
	}
	if len(file.Contacts) > MaxKnownNodes {
		return nil, fmt.Errorf("known nodes: %d contacts exceeds cap %d", len(file.Contacts), MaxKnownNodes)
	}
	contacts := make([]Contact, 0, len(file.Contacts))
	seenID := make(map[ID]bool, len(file.Contacts))
	seenAddr := make(map[string]bool, len(file.Contacts))
	for _, kn := range file.Contacts {
		id, err := ParseID(kn.ID)
		if err != nil {
			return nil, fmt.Errorf("known nodes: %w", err)
		}
		if id.IsZero() {
			return nil, fmt.Errorf("known nodes: contact at %q has a zero ID", kn.Addr)
		}
		if err := ValidateAddr(kn.Addr); err != nil {
			return nil, fmt.Errorf("known nodes: %w", err)
		}
		if seenID[id] {
			return nil, fmt.Errorf("known nodes: duplicate ID %s", id)
		}
		if seenAddr[kn.Addr] {
			return nil, fmt.Errorf("known nodes: duplicate address %q", kn.Addr)
		}
		seenID[id] = true
		seenAddr[kn.Addr] = true
		contacts = append(contacts, Contact{ID: id, Addr: kn.Addr})
	}
	return contacts, nil
}

// SaveKnownNodes persists this node's current routing table to
// path, so a later process can rejoin through the same nodes.
func (n *Node) SaveKnownNodes(path string) error {
	return SaveContacts(path, n.routing.Contacts())
}

// LoadKnownNodes folds a saved contact list into this node's
// routing table as unverified (stale) hints and returns how many
// were admitted — the node's own ID and contacts that land in a
// full bucket are skipped, not errors. The contacts' addresses
// are what Bootstrap pings; their IDs are only believed once a
// reply actually carries them.
func (n *Node) LoadKnownNodes(path string) (int, error) {
	contacts, err := LoadContacts(path)
	if err != nil {
		return 0, err
	}
	added := 0
	for _, c := range contacts {
		if n.routing.addSeen(c, time.Time{}) {
			added++
		}
	}
	return added, nil
}
