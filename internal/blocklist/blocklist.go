// Package blocklist parses an operator-supplied IP blocklist: the
// addresses this node refuses to talk to, in either direction.
//
// The format is one entry per line:
//
//	# a comment
//	203.0.113.7                  a single IPv4 address
//	198.51.100.0/24              an IPv4 network
//	2001:db8::/32                an IPv6 network
//	192.0.2.10 - 192.0.2.20      an inclusive address range
//	!198.51.100.9                an allow exception inside a block
//
// Blank lines and comments (whole-line or trailing, after a space)
// are ignored. An allow exception always wins over a block, whatever
// order the lines appear in, so a broad network can be blocked while
// one known-good host inside it stays reachable. Anything else on a
// line is an error naming the line: a blocklist with a typo must fail
// loudly at startup, never silently block less (or more) than the
// operator wrote.
package blocklist

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strings"
)

// MaxEntries bounds a parsed list. A blocklist is operator input,
// not peer input, but a runaway file (or a binary file passed by
// mistake) should still fail fast instead of eating memory.
const MaxEntries = 100_000

// entry is one parsed line: either a prefix (a single address is a
// /32 or /128) or an inclusive range, marked allow or block.
type entry struct {
	prefix netip.Prefix // valid when range_ is false
	lo, hi netip.Addr   // valid when range_ is true
	range_ bool
	allow  bool
	text   string // canonical spelling, for reporting and dedupe
}

func (e entry) contains(ip netip.Addr) bool {
	if e.range_ {
		return ip.Compare(e.lo) >= 0 && ip.Compare(e.hi) <= 0
	}
	return e.prefix.Contains(ip)
}

// List is a parsed blocklist. The zero value (and a nil *List)
// blocks nothing.
type List struct {
	blocks []entry
	allows []entry
}

// Parse reads a blocklist from r. It returns an error naming the
// offending line for any line it cannot understand, and for a list
// with more than MaxEntries entries. Duplicate entries collapse.
func Parse(r io.Reader) (*List, error) {
	l := &List{}
	seen := make(map[string]bool)
	sc := bufio.NewScanner(r)
	// Lines are short; the cap only stops a binary file from being
	// scanned as one giant "line".
	sc.Buffer(make([]byte, 0, 4096), 64*1024)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(sc.Text())
		if i := strings.Index(line, " #"); i >= 0 {
			line = strings.TrimSpace(line[:i])
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		e, err := parseEntry(line)
		if err != nil {
			return nil, fmt.Errorf("blocklist line %d: %w", lineNo, err)
		}
		if seen[e.text] {
			continue
		}
		seen[e.text] = true
		if len(l.blocks)+len(l.allows) >= MaxEntries {
			return nil, fmt.Errorf("blocklist line %d: more than %d entries", lineNo, MaxEntries)
		}
		if e.allow {
			l.allows = append(l.allows, e)
		} else {
			l.blocks = append(l.blocks, e)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read blocklist: %w", err)
	}
	return l, nil
}

// parseEntry parses one non-empty, comment-free line.
func parseEntry(line string) (entry, error) {
	e := entry{}
	rest := line
	if strings.HasPrefix(rest, "!") {
		e.allow = true
		rest = strings.TrimSpace(rest[1:])
		if rest == "" {
			return e, fmt.Errorf("%q: allow exception with nothing after '!'", line)
		}
	}
	// Range form: "lo - hi". A bare address never contains " - ",
	// and neither does a prefix, so the split is unambiguous.
	if lo, hi, ok := strings.Cut(rest, " - "); ok {
		loIP, err := parseIP(strings.TrimSpace(lo))
		if err != nil {
			return e, fmt.Errorf("%q: %w", line, err)
		}
		hiIP, err := parseIP(strings.TrimSpace(hi))
		if err != nil {
			return e, fmt.Errorf("%q: %w", line, err)
		}
		if loIP.Is4() != hiIP.Is4() {
			return e, fmt.Errorf("%q: range mixes IPv4 and IPv6", line)
		}
		if loIP.Compare(hiIP) > 0 {
			return e, fmt.Errorf("%q: range start is after its end", line)
		}
		e.range_, e.lo, e.hi = true, loIP, hiIP
		e.text = loIP.String() + " - " + hiIP.String()
	} else if strings.Contains(rest, "/") {
		p, err := netip.ParsePrefix(rest)
		if err != nil {
			return e, fmt.Errorf("%q: %w", line, err)
		}
		// Host bits set (198.51.100.9/24) almost always mean the
		// operator meant the network; mask rather than reject,
		// and report the canonical network so the startup line
		// shows what is actually blocked.
		addr, bits := p.Addr(), p.Bits()
		if addr.Is4In6() {
			if bits < 96 {
				return e, fmt.Errorf("%q: IPv4-in-IPv6 prefix wider than /96 cannot be matched as IPv4", line)
			}
			addr, bits = addr.Unmap(), bits-96
		}
		if addr.Zone() != "" {
			return e, fmt.Errorf("%q: prefix carries a zone, which a blocklist cannot match", line)
		}
		p = netip.PrefixFrom(addr, bits).Masked()
		e.prefix = p
		e.text = p.String()
	} else {
		ip, err := parseIP(rest)
		if err != nil {
			return e, fmt.Errorf("%q: %w", line, err)
		}
		e.prefix = netip.PrefixFrom(ip, ip.BitLen())
		e.text = ip.String()
	}
	if e.allow {
		e.text = "!" + e.text
	}
	return e, nil
}

// parseIP parses one address and normalises IPv4-in-IPv6 to plain
// IPv4, so a peer arriving either way matches the same entries.
func parseIP(s string) (netip.Addr, error) {
	ip, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, err
	}
	if ip.Zone() != "" {
		return netip.Addr{}, fmt.Errorf("address %q carries a zone, which a blocklist cannot match", s)
	}
	return ip.Unmap(), nil
}

// Len is the number of entries (blocks plus allow exceptions).
func (l *List) Len() int {
	if l == nil {
		return 0
	}
	return len(l.blocks) + len(l.allows)
}

// Blocks and Allows report the entry counts by kind, for the
// startup line that tells the operator what was loaded.
func (l *List) Blocks() int {
	if l == nil {
		return 0
	}
	return len(l.blocks)
}

func (l *List) Allows() int {
	if l == nil {
		return 0
	}
	return len(l.allows)
}

// Contains reports whether ip is blocked: matched by a block entry
// and by no allow exception.
func (l *List) Contains(ip netip.Addr) bool {
	if l == nil || !ip.IsValid() {
		return false
	}
	ip = ip.Unmap()
	for _, e := range l.allows {
		if e.contains(ip) {
			return false
		}
	}
	for _, e := range l.blocks {
		if e.contains(ip) {
			return true
		}
	}
	return false
}

// ContainsAddr is Contains for a connection's remote address.
// Addresses with no IP in them (net.Pipe in tests) are never
// blocked: there is nothing to match them against.
func (l *List) ContainsAddr(addr net.Addr) bool {
	if l == nil || addr == nil {
		return false
	}
	if tcp, ok := addr.(*net.TCPAddr); ok && tcp.IP != nil {
		if ip, ok := netip.AddrFromSlice(tcp.IP); ok {
			return l.Contains(ip)
		}
		return false
	}
	if host, _, err := net.SplitHostPort(addr.String()); err == nil {
		if ip, err := netip.ParseAddr(host); err == nil {
			return l.Contains(ip)
		}
	}
	return false
}

// ContainsHostPort reports whether a "host:port" peer address names
// a blocked IP literal. Hostnames return false here — they can only
// be judged after dialling, against the connection's remote
// address — so this is the cheap pre-dial check, never the only one.
func (l *List) ContainsHostPort(hostPort string) bool {
	if l == nil {
		return false
	}
	host, _, err := net.SplitHostPort(hostPort)
	if err != nil {
		return false
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return l.Contains(ip)
}
