package dht

import (
	"strings"
	"testing"
)

func mustID(t *testing.T, s string) ID {
	t.Helper()
	id, err := ParseID(s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestParseIDRoundTrip(t *testing.T) {
	s := strings.Repeat("ab", IDSize)
	id := mustID(t, strings.ToUpper(s))
	if id.String() != s {
		t.Fatalf("String() = %q, want %q", id.String(), s)
	}
	for _, bad := range []string{"", "zz", strings.Repeat("ab", IDSize-1), strings.Repeat("ab", IDSize+1)} {
		if _, err := ParseID(bad); err == nil {
			t.Errorf("ParseID(%q) accepted", bad)
		}
	}
}

func TestRandomIDIsNonZeroAndUnique(t *testing.T) {
	a, err := RandomID()
	if err != nil {
		t.Fatal(err)
	}
	b, err := RandomID()
	if err != nil {
		t.Fatal(err)
	}
	if a.IsZero() || b.IsZero() || a == b {
		t.Fatalf("random IDs %s %s", a, b)
	}
}

func TestDistanceAndCloser(t *testing.T) {
	zero := ID{}
	near := mustID(t, strings.Repeat("00", IDSize-1)+"01")
	far := mustID(t, "80"+strings.Repeat("00", IDSize-1))
	if Distance(zero, zero) != zero {
		t.Fatal("distance to self is not zero")
	}
	if Distance(near, far) != Distance(far, near) {
		t.Fatal("distance is not symmetric")
	}
	if !Closer(zero, near, far) || Closer(zero, far, near) {
		t.Fatal("Closer misorders near/far")
	}
	if Closer(zero, near, near) {
		t.Fatal("Closer reports a tie as strictly closer")
	}
}

func TestBucketIndex(t *testing.T) {
	zero := ID{}
	cases := []struct {
		other string
		want  int
	}{
		{strings.Repeat("00", IDSize), -1},
		{"80" + strings.Repeat("00", IDSize-1), 0},
		{"40" + strings.Repeat("00", IDSize-1), 1},
		{"01" + strings.Repeat("00", IDSize-1), 7},
		{"00" + "80" + strings.Repeat("00", IDSize-2), 8},
		{strings.Repeat("00", IDSize-1) + "01", 255},
	}
	for _, c := range cases {
		if got := BucketIndex(zero, mustID(t, c.other)); got != c.want {
			t.Errorf("BucketIndex(%s) = %d, want %d", c.other, got, c.want)
		}
	}
}
