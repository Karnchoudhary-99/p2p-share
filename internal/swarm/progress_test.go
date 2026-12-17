package swarm

import "testing"

func TestProgressPercent(t *testing.T) {
	cases := []struct {
		p    Progress
		want float64
	}{
		{Progress{Have: 0, Total: 4, BytesHave: 0, BytesTotal: 1000}, 0},
		{Progress{Have: 1, Total: 4, BytesHave: 250, BytesTotal: 1000}, 25},
		// Byte percent, not piece percent: the short last piece
		// makes 3 of 4 pieces more than 75% of the bytes here.
		{Progress{Have: 3, Total: 4, BytesHave: 900, BytesTotal: 1000}, 90},
		{Progress{Have: 4, Total: 4, BytesHave: 1000, BytesTotal: 1000}, 100},
		// Nothing wanted is complete, never NaN.
		{Progress{}, 100},
		// Defensive clamps: a snapshot can never report outside
		// 0-100 however it was assembled.
		{Progress{BytesHave: -5, BytesTotal: 1000}, 0},
		{Progress{BytesHave: 2000, BytesTotal: 1000}, 100},
	}
	for _, c := range cases {
		if got := c.p.Percent(); got != c.want {
			t.Errorf("%+v: Percent() = %v, want %v", c.p, got, c.want)
		}
	}
}

func TestProgressCompleteAndMissing(t *testing.T) {
	if !(Progress{}).Complete() {
		t.Error("empty wanted set should be complete")
	}
	if (Progress{Have: 3, Total: 4}).Complete() {
		t.Error("3/4 pieces reported complete")
	}
	if !(Progress{Have: 4, Total: 4}).Complete() {
		t.Error("4/4 pieces not complete")
	}
	if got := (Progress{BytesHave: 250, BytesTotal: 1000}).BytesMissing(); got != 750 {
		t.Errorf("BytesMissing = %d, want 750", got)
	}
	if got := (Progress{BytesHave: 1200, BytesTotal: 1000}).BytesMissing(); got != 0 {
		t.Errorf("BytesMissing over-complete = %d, want 0", got)
	}
}
