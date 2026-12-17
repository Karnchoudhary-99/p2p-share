package magnet

import (
	"reflect"
	"strings"
	"testing"
)

// FuzzParse feeds arbitrary pasted text to the magnet parser. A link
// is untrusted input: Parse must never panic, and any link it accepts
// must survive a String -> Parse round trip unchanged (the canonical
// rendering is what get prints and what users re-share).
func FuzzParse(f *testing.F) {
	root := strings.Repeat("ab", 32)
	f.Add("magnet:?xt=urn:p2p-share:" + root)
	f.Add("magnet:?xt=urn:p2p-share:" + root + "&dn=hello.txt&tr=http%3A%2F%2Flocalhost%3A6969&x.pe=127.0.0.1%3A6881&ws=https%3A%2F%2Fexample.com%2Ffile&x.pk=" + strings.Repeat("cd", 32))
	f.Add("magnet:?xt=urn:p2p-share:" + strings.ToUpper(root))
	f.Add("magnet:?xt=urn:btih:" + root)
	f.Add("magnet:?dn=no-xt")
	f.Add("magnet:?xt=urn:p2p-share:xyz")
	f.Add("magnet:")
	f.Add("")
	f.Add("not a link at all")
	f.Add("magnet:?xt=urn:p2p-share:" + root + "&xt=urn:p2p-share:" + root)
	f.Fuzz(func(t *testing.T, s string) {
		l, err := Parse(s)
		if err != nil {
			return
		}
		again, err := Parse(l.String())
		if err != nil {
			t.Fatalf("Parse(%q) ok but re-Parse(%q) failed: %v", s, l.String(), err)
		}
		if !reflect.DeepEqual(l, again) {
			t.Fatalf("round trip changed link: %+v -> %+v", l, again)
		}
	})
}
