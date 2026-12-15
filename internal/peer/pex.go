package peer

import (
	"fmt"
	"net"
	"strconv"
	"strings"
)

// Peer exchange (PEX) lets connected peers gossip the listen
// addresses of other swarm members, so a leecher that started with
// one peer can discover the rest without a tracker or DHT lookup.
// Addresses are untrusted hints, exactly like tracker results: the
// worst a bad hint can do is waste one dial, because the handshake
// pins the swarm and every piece is hash-verified. The bounds below
// keep that waste small — a peer cannot make us dial unboundedly or
// store unbounded state by gossiping.

// MaxPeerExchangeAddrs caps the addresses in one peer-exchange
// message. Fifty is far more than a download can usefully dial at
// once; a sender with more known peers sends the freshest fifty.
const MaxPeerExchangeAddrs = 50

// NormalizePeerAddr validates one host:port listen address and
// returns its canonical form (lowercase hostname, canonical IP,
// decimal port without leading zeros), so the same peer gossiped
// in different spellings de-duplicates to one entry. Hostnames and
// IPv4/IPv6 literals are accepted; unspecified addresses
// (0.0.0.0, ::), port 0, service names, zones and anything with
// whitespace or URL punctuation are not — none of those is an
// address another peer could dial.
func NormalizePeerAddr(addr string) (string, error) {
	if addr == "" || len(addr) > 255 || strings.ContainsAny(addr, " \t\r\n/%@") {
		return "", fmt.Errorf("%w: peer address %q", ErrMalformedPayload, addr)
	}
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return "", fmt.Errorf("%w: peer address %q: %v", ErrMalformedPayload, addr, err)
	}
	if host == "" || portStr == "" {
		return "", fmt.Errorf("%w: peer address %q", ErrMalformedPayload, addr)
	}
	for _, r := range portStr {
		if r < '0' || r > '9' {
			return "", fmt.Errorf("%w: peer address %q has non-numeric port", ErrMalformedPayload, addr)
		}
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return "", fmt.Errorf("%w: peer address %q has out-of-range port", ErrMalformedPayload, addr)
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsUnspecified() {
			return "", fmt.Errorf("%w: peer address %q is unspecified", ErrMalformedPayload, addr)
		}
		return net.JoinHostPort(ip.String(), strconv.Itoa(port)), nil
	}
	// A dotted all-numeric host that is not a valid IP literal
	// (leading zeros, out-of-range octets) is ambiguous — some
	// resolvers read it as octal — so it is not gossipable either.
	numeric := true
	for _, r := range host {
		if !(r >= '0' && r <= '9' || r == '.') {
			numeric = false
			break
		}
	}
	if numeric {
		return "", fmt.Errorf("%w: peer address %q has bad host", ErrMalformedPayload, addr)
	}
	// Hostname: dot-separated labels of letters, digits and interior
	// hyphens. One trailing dot (fully-qualified form) is dropped.
	name := strings.ToLower(strings.TrimSuffix(host, "."))
	if name == "" || len(name) > 253 {
		return "", fmt.Errorf("%w: peer address %q has bad host", ErrMalformedPayload, addr)
	}
	for _, label := range strings.Split(name, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", fmt.Errorf("%w: peer address %q has bad host", ErrMalformedPayload, addr)
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return "", fmt.Errorf("%w: peer address %q has bad host", ErrMalformedPayload, addr)
			}
		}
	}
	return net.JoinHostPort(name, strconv.Itoa(port)), nil
}

// NewPeerExchange builds a peer-exchange message gossiping addrs.
// The payload is a sequence of length-prefixed UTF-8 host:port
// strings:
//
//	[1-byte length][address] [1-byte length][address] ...
//
// Addresses are normalised and must be unique after normalisation;
// an empty list is an error (there is nothing to gossip, so send
// nothing). Order is preserved — callers put the freshest first.
func NewPeerExchange(addrs []string) (*Message, error) {
	if len(addrs) == 0 {
		return nil, fmt.Errorf("%w: peer-exchange carries no addresses", ErrMalformedPayload)
	}
	if len(addrs) > MaxPeerExchangeAddrs {
		return nil, fmt.Errorf("%w: peer-exchange carries %d addresses, max %d",
			ErrMalformedPayload, len(addrs), MaxPeerExchangeAddrs)
	}
	seen := make(map[string]bool, len(addrs))
	var payload []byte
	for _, addr := range addrs {
		normalised, err := NormalizePeerAddr(addr)
		if err != nil {
			return nil, err
		}
		if seen[normalised] {
			return nil, fmt.Errorf("%w: peer-exchange repeats %s", ErrMalformedPayload, normalised)
		}
		seen[normalised] = true
		payload = append(payload, byte(len(normalised)))
		payload = append(payload, normalised...)
	}
	return &Message{Type: MsgPeerExchange, Payload: payload}, nil
}

// PeerExchange parses a peer-exchange message into normalised
// addresses. The shape is validated strictly — truncated entries,
// trailing bytes, duplicates, invalid addresses and over-long
// lists are all rejected whole, never half-applied.
func (m *Message) PeerExchange() ([]string, error) {
	if m.Type != MsgPeerExchange {
		return nil, fmt.Errorf("%w: %s is not peer-exchange", ErrMalformedPayload, m.Type)
	}
	if len(m.Payload) == 0 {
		return nil, fmt.Errorf("%w: peer-exchange payload is empty", ErrMalformedPayload)
	}
	var addrs []string
	seen := make(map[string]bool)
	for rest := m.Payload; len(rest) > 0; {
		n := int(rest[0])
		rest = rest[1:]
		if n == 0 || n > len(rest) {
			return nil, fmt.Errorf("%w: peer-exchange entry length %d overruns %d payload bytes",
				ErrMalformedPayload, n, len(rest))
		}
		addr, err := NormalizePeerAddr(string(rest[:n]))
		if err != nil {
			return nil, err
		}
		rest = rest[n:]
		if seen[addr] {
			return nil, fmt.Errorf("%w: peer-exchange repeats %s", ErrMalformedPayload, addr)
		}
		seen[addr] = true
		addrs = append(addrs, addr)
		if len(addrs) > MaxPeerExchangeAddrs {
			return nil, fmt.Errorf("%w: peer-exchange carries more than %d addresses",
				ErrMalformedPayload, MaxPeerExchangeAddrs)
		}
	}
	return addrs, nil
}
