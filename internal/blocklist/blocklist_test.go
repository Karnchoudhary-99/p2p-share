package blocklist

import (
	"net"
	"net/netip"
	"strings"
	"testing"
)

func mustParse(t *testing.T, text string) *List {
	t.Helper()
	l, err := Parse(strings.NewReader(text))
	if err != nil {
		t.Fatalf("Parse(%q): %v", text, err)
	}
	return l
}

func TestParseAndContains(t *testing.T) {
	l := mustParse(t, `
# known-bad ranges
203.0.113.7
198.51.100.0/24   # a whole network, trailing comment
192.0.2.10 - 192.0.2.20
2001:db8:dead::/48
!198.51.100.9
`)
	if l.Blocks() != 4 || l.Allows() != 1 || l.Len() != 5 {
		t.Fatalf("counts blocks=%d allows=%d len=%d, want 4/1/5", l.Blocks(), l.Allows(), l.Len())
	}
	cases := []struct {
		ip      string
		blocked bool
	}{
		{"203.0.113.7", true},
		{"203.0.113.8", false},
		{"198.51.100.1", true},
		{"198.51.100.255", true},
		{"198.51.100.9", false}, // allow exception wins
		{"198.51.101.1", false},
		{"192.0.2.9", false},
		{"192.0.2.10", true}, // range ends are inclusive
		{"192.0.2.20", true},
		{"192.0.2.21", false},
		{"2001:db8:dead::1", true},
		{"2001:db8:beef::1", false},
		{"::ffff:203.0.113.7", true}, // IPv4-in-IPv6 matches the IPv4 entry
		{"127.0.0.1", false},
	}
	for _, c := range cases {
		if got := l.Contains(netip.MustParseAddr(c.ip)); got != c.blocked {
			t.Errorf("Contains(%s) = %v, want %v", c.ip, got, c.blocked)
		}
	}
}

func TestAllowExceptionOrderDoesNotMatter(t *testing.T) {
	// The exception comes first here; it must still win.
	l := mustParse(t, "!10.0.0.5\n10.0.0.0/8\n")
	if l.Contains(netip.MustParseAddr("10.0.0.5")) {
		t.Fatal("allow exception before the block did not win")
	}
	if !l.Contains(netip.MustParseAddr("10.0.0.6")) {
		t.Fatal("neighbour of the exception is not blocked")
	}
}

func TestHostBitsInPrefixAreMasked(t *testing.T) {
	l := mustParse(t, "198.51.100.9/24\n")
	if !l.Contains(netip.MustParseAddr("198.51.100.200")) {
		t.Fatal("198.51.100.9/24 did not block its whole network")
	}
}

func TestDuplicatesCollapse(t *testing.T) {
	l := mustParse(t, "203.0.113.7\n203.0.113.7\n198.51.100.9/24\n198.51.100.0/24\n")
	if l.Len() != 2 {
		t.Fatalf("Len = %d, want 2 after dedupe", l.Len())
	}
}

func TestParseRejectsBadLines(t *testing.T) {
	for _, text := range []string{
		"not-an-ip\n",
		"203.0.113.999\n",
		"198.51.100.0/33\n",
		"192.0.2.20 - 192.0.2.10\n", // reversed range
		"192.0.2.1 - 2001:db8::1\n", // mixed families
		"!\n",                       // empty exception
		"fe80::1%eth0\n",            // zone cannot be matched
		"::ffff:198.51.100.0/24\n",  // 4-in-6 wider than /96
		"203.0.113.7 extra words\n", // trailing junk
		"ok\n203.0.113.7\n",         // error names its line
	} {
		if _, err := Parse(strings.NewReader(text)); err == nil {
			t.Errorf("Parse(%q) succeeded, want error", text)
		}
	}
	_, err := Parse(strings.NewReader("# fine\n\nbogus\n"))
	if err == nil || !strings.Contains(err.Error(), "line 3") {
		t.Fatalf("err = %v, want it to name line 3", err)
	}
}

func TestEmptyAndNilBlockNothing(t *testing.T) {
	l := mustParse(t, "# only a comment\n\n")
	ip := netip.MustParseAddr("203.0.113.7")
	if l.Len() != 0 || l.Contains(ip) {
		t.Fatal("empty list blocks something")
	}
	var nilList *List
	if nilList.Len() != 0 || nilList.Contains(ip) ||
		nilList.ContainsAddr(&net.TCPAddr{IP: net.ParseIP("203.0.113.7"), Port: 6881}) ||
		nilList.ContainsHostPort("203.0.113.7:6881") {
		t.Fatal("nil list blocks something")
	}
}

func TestContainsAddrAndHostPort(t *testing.T) {
	l := mustParse(t, "203.0.113.0/24\n")
	if !l.ContainsAddr(&net.TCPAddr{IP: net.ParseIP("203.0.113.7"), Port: 6881}) {
		t.Fatal("TCPAddr in the blocked network not matched")
	}
	if l.ContainsAddr(&net.TCPAddr{IP: net.ParseIP("192.0.2.7"), Port: 6881}) {
		t.Fatal("TCPAddr outside the network matched")
	}
	if l.ContainsAddr(nil) {
		t.Fatal("nil address matched")
	}
	if !l.ContainsHostPort("203.0.113.7:6881") {
		t.Fatal("blocked host:port literal not matched")
	}
	if l.ContainsHostPort("peer.example.com:6881") {
		t.Fatal("hostname judged before dialling")
	}
	if l.ContainsHostPort("not a host port") {
		t.Fatal("malformed host:port matched")
	}
}
