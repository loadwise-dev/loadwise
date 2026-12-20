package yamlkit

import "testing"

func TestLineCounterLinePos(t *testing.T) {
	counter := &LineCounter{}
	for _, offset := range []int{0, 5, 9} {
		counter.AddNewLine(offset)
	}
	cases := []struct {
		offset int
		want   LinePosition
	}{{0, LinePosition{1, 1}}, {3, LinePosition{1, 4}}, {5, LinePosition{2, 1}}, {8, LinePosition{2, 4}}, {9, LinePosition{3, 1}}, {20, LinePosition{3, 12}}}
	for _, testCase := range cases {
		if got := counter.LinePos(testCase.offset); got != testCase.want {
			t.Errorf("LinePos(%d) = %+v, want %+v", testCase.offset, got, testCase.want)
		}
	}
	empty := &LineCounter{}
	if got := empty.LinePos(7); got != (LinePosition{0, 7}) {
		t.Errorf("empty counter LinePos(7) = %+v", got)
	}
}
