// Package dht implements trackerless peer discovery: a small
// Kademlia-style distributed hash table over UDP.
//
// Every node has a random 256-bit ID in the same space as manifest
// root hashes, so "the nodes closest to a root hash" is a meaningful
// place to store and look up the peers serving that swarm. A seeder
// announces itself to those nodes; a leecher asks them. No central
// tracker is involved, and — exactly as with the tracker — the DHT
// is untrusted: it can return wrong or hostile addresses, but piece
// hashes in the manifest still decide what is accepted.
package dht

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"math/bits"
	"strings"
)

// IDSize is the node ID length in bytes: 256 bits, matching the
// SHA-256 manifest root hashes that key peer lookups.
const IDSize = 32

// ID is a node identifier (or a lookup key) in the 256-bit space.
type ID [IDSize]byte

// RandomID returns a fresh random node ID. IDs are not persisted:
// a restarted node rejoins as a new node and re-announces, which
// keeps stale routing entries from pointing at a previous life.
func RandomID() (ID, error) {
	var id ID
	if _, err := rand.Read(id[:]); err != nil {
		return ID{}, fmt.Errorf("generate node ID: %w", err)
	}
	return id, nil
}

// ParseID decodes a hex-encoded ID (a node ID or a manifest root
// hash). Upper-case hex is accepted; String always renders lower.
func ParseID(s string) (ID, error) {
	raw, err := hex.DecodeString(strings.TrimSpace(s))
	if err != nil || len(raw) != IDSize {
		return ID{}, fmt.Errorf("id %q is not a hex-encoded %d-byte value", s, IDSize)
	}
	var id ID
	copy(id[:], raw)
	return id, nil
}

// String renders the ID as lower-case hex, the same form manifest
// root hashes use everywhere else in p2p-share.
func (id ID) String() string {
	return hex.EncodeToString(id[:])
}

// IsZero reports whether the ID is all zero bytes. A zero ID is
// never a real node (RandomID could produce one with probability
// 2^-256, and a peer claiming it is malformed or hostile).
func (id ID) IsZero() bool {
	return id == ID{}
}

// Distance returns the XOR distance between two IDs. XOR distance
// is the Kademlia metric: it is symmetric, zero only for identical
// IDs, and the leading zeros of the result say how much prefix the
// two IDs share.
func Distance(a, b ID) ID {
	var d ID
	for i := range d {
		d[i] = a[i] ^ b[i]
	}
	return d
}

// Closer reports whether a is strictly closer to target than b.
// Ties (a == b) report false, so sorting with Closer is stable for
// duplicate contacts.
func Closer(target, a, b ID) bool {
	da := Distance(target, a)
	db := Distance(target, b)
	return bytes.Compare(da[:], db[:]) < 0
}

// BucketIndex returns which k-bucket of self's routing table other
// belongs in: the position of the first differing bit, 0 (differ in
// the very first bit — the far half of the space) to 255 (differ
// only in the last bit). It returns -1 when other == self, since a
// node never routes to itself.
func BucketIndex(self, other ID) int {
	d := Distance(self, other)
	for i, b := range d {
		if b != 0 {
			return i*8 + bits.LeadingZeros8(b)
		}
	}
	return -1
}
