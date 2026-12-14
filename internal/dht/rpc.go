package dht

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// RPC types. Queries are answered by a single "response" message
// carrying the same transaction ID; an "error" field in the
// response reports a rejected query (for example a bad announce
// token) without tearing anything down.
const (
	MsgPing         = "ping"
	MsgFindNode     = "find_node"
	MsgGetPeers     = "get_peers"
	MsgAnnouncePeer = "announce_peer"
	MsgResponse     = "response"
)

// MaxDatagram bounds one RPC datagram. A response carries at most
// BucketSize contacts or MaxPeersPerRoot addresses, both far below
// this; anything larger is dropped unread.
const MaxDatagram = 8192

// MaxNodesReturned / MaxPeersReturned bound what one response may
// claim, whatever a remote node sends. Receivers enforce them on
// decode so a hostile node cannot make a lookup allocate or dial
// without limit.
const (
	MaxNodesReturned = BucketSize
	MaxPeersReturned = 50
)

// wireContact is a Contact as it travels in a response.
type wireContact struct {
	ID   string `json:"id"`
	Addr string `json:"addr"`
}

// Message is one DHT RPC datagram, JSON-encoded. JSON keeps the
// protocol inspectable with tcpdump and trivially bounded; the
// volume (a handful of datagrams per lookup) does not need a
// binary encoding.
type Message struct {
	Type string `json:"type"`
	// TxID matches a response to its query. Random per query, so
	// a forged response must guess it to be believed.
	TxID uint32 `json:"tx"`
	// ID is the sender's node ID.
	ID string `json:"id"`
	// Target is the key of a find_node query (hex).
	Target string `json:"target,omitempty"`
	// Root is the manifest root hash of a get_peers or
	// announce_peer query (hex).
	Root string `json:"root,omitempty"`
	// Port is the TCP port an announce_peer sender serves pieces
	// on. The host part is never taken from the message — the
	// receiver uses the datagram's source IP — so a node can only
	// announce itself, never frame a third party.
	Port int `json:"port,omitempty"`
	// Token proves the announcer recently asked this node for
	// peers: get_peers responses carry one, announce_peer must
	// present it. It binds announces to an IP that can receive
	// replies, blunting spoofed-source flooding.
	Token string `json:"token,omitempty"`
	// Nodes are the closest contacts a responder knows.
	Nodes []wireContact `json:"nodes,omitempty"`
	// Peers are announced piece-serving addresses for Root.
	Peers []string `json:"peers,omitempty"`
	// Error, when set on a response, rejects the query.
	Error string `json:"error,omitempty"`
}

// Encode serialises a message, refusing to produce a datagram
// larger than MaxDatagram.
func (m *Message) Encode() ([]byte, error) {
	raw, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	if len(raw) > MaxDatagram {
		return nil, fmt.Errorf("dht message is %d bytes, over the %d cap", len(raw), MaxDatagram)
	}
	return raw, nil
}

// DecodeMessage parses and validates one datagram. Anything
// malformed — oversized, unknown fields, unknown type, a zero or
// unparseable sender ID, a missing query key, oversized node/peer
// lists, undialable addresses — is rejected whole, never
// half-applied.
func DecodeMessage(raw []byte) (*Message, error) {
	if len(raw) == 0 || len(raw) > MaxDatagram {
		return nil, fmt.Errorf("dht datagram is %d bytes, cap is %d", len(raw), MaxDatagram)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var m Message
	if err := dec.Decode(&m); err != nil {
		return nil, fmt.Errorf("decode dht message: %w", err)
	}
	if dec.More() {
		return nil, fmt.Errorf("decode dht message: trailing data")
	}
	sender, err := ParseID(m.ID)
	if err != nil || sender.IsZero() {
		return nil, fmt.Errorf("dht message has invalid sender id %q", m.ID)
	}
	switch m.Type {
	case MsgPing, MsgResponse:
	case MsgFindNode:
		if _, err := ParseID(m.Target); err != nil {
			return nil, fmt.Errorf("find_node target: %w", err)
		}
	case MsgGetPeers:
		if _, err := ParseID(m.Root); err != nil {
			return nil, fmt.Errorf("get_peers root: %w", err)
		}
	case MsgAnnouncePeer:
		if _, err := ParseID(m.Root); err != nil {
			return nil, fmt.Errorf("announce_peer root: %w", err)
		}
		if m.Port < 1 || m.Port > 65535 {
			return nil, fmt.Errorf("announce_peer port %d is invalid", m.Port)
		}
		if m.Token == "" {
			return nil, fmt.Errorf("announce_peer without a token")
		}
	default:
		return nil, fmt.Errorf("unknown dht message type %q", m.Type)
	}
	if len(m.Nodes) > MaxNodesReturned {
		return nil, fmt.Errorf("dht response claims %d nodes, cap is %d", len(m.Nodes), MaxNodesReturned)
	}
	for _, n := range m.Nodes {
		id, err := ParseID(n.ID)
		if err != nil || id.IsZero() {
			return nil, fmt.Errorf("dht response has invalid node id %q", n.ID)
		}
		if err := ValidateAddr(n.Addr); err != nil {
			return nil, err
		}
	}
	if len(m.Peers) > MaxPeersReturned {
		return nil, fmt.Errorf("dht response claims %d peers, cap is %d", len(m.Peers), MaxPeersReturned)
	}
	for _, p := range m.Peers {
		if err := ValidateAddr(p); err != nil {
			return nil, err
		}
	}
	return &m, nil
}

// SenderID returns the validated sender ID.
func (m *Message) SenderID() ID {
	id, _ := ParseID(m.ID)
	return id
}

// Contacts converts the response's node list to Contacts.
func (m *Message) Contacts() []Contact {
	out := make([]Contact, 0, len(m.Nodes))
	for _, n := range m.Nodes {
		id, err := ParseID(n.ID)
		if err != nil {
			continue // unreachable after DecodeMessage; stay safe
		}
		out = append(out, Contact{ID: id, Addr: n.Addr})
	}
	return out
}

// SetContacts fills the node list from Contacts.
func (m *Message) SetContacts(contacts []Contact) {
	m.Nodes = nil
	for _, c := range contacts {
		m.Nodes = append(m.Nodes, wireContact{ID: c.ID.String(), Addr: c.Addr})
	}
}
