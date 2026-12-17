package blocklist

import (
	"net/netip"
	"strings"
	"testing"
)

// FuzzParse feeds arbitrary file content to the blocklist parser —
// lists are often downloaded from third parties, so the file is
// untrusted. Parse must never panic, counts must agree, and an
// allow entry must always win over a block covering the same
// address (the documented exception rule).
func FuzzParse(f *testing.F) {
	f.Add("203.0.113.0/24\n!203.0.113.7\n")
	f.Add("# comment\n192.0.2.1\n198.51.100.10-198.51.100.20 # range\n")
	f.Add("::1\n2001:db8::/32\n")
	f.Add("not-an-ip\n")
	f.Add("999.999.999.999\n")
	f.Add("")
	f.Fuzz(func(t *testing.T, s string) {
		l, err := Parse(strings.NewReader(s))
		if err != nil {
			return
		}
		if l.Len() != l.Blocks()+l.Allows() {
			t.Fatalf("counts disagree: Len=%d Blocks=%d Allows=%d",
				l.Len(), l.Blocks(), l.Allows())
		}
		// Contains must answer for any address without panicking,
		// including the zero Addr and IPv4-in-IPv6 forms.
		for _, ip := range []netip.Addr{
			netip.IPv4Unspecified(),
			netip.MustParseAddr("203.0.113.7"),
			netip.MustParseAddr("::ffff:203.0.113.7"),
			netip.MustParseAddr("2001:db8::1"),
			{},
		} {
			_ = l.Contains(ip)
		}
		// Allow-wins: every allow entry's own network address is
		// allowed, even inside a blocked network.
		for _, e := range l.allows {
			addr := e.prefix.Addr()
			if e.range_ {
				addr = e.lo
			}
			if l.Contains(addr) {
				t.Fatalf("allow entry %s is blocked", e.text)
			}
		}
	})
}
