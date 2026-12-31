package edit

import (
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestLineHunksRebuildTheNewText(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	rows := func() []string {
		result := make([]string, random.IntN(12))
		for index := range result {
			result[index] = string(rune('a' + random.IntN(4)))
		}
		return result
	}
	for range 5000 {
		before, after := rows(), rows()
		hunks, ok := LineHunks(before, after)
		if !ok {
			t.Fatal("small texts are always compared")
		}
		rebuilt := slices.Clone(before)
		for _, hunk := range slices.Backward(hunks) {
			rebuilt = slices.Replace(rebuilt, hunk.Start, hunk.End, hunk.Rows...)
		}
		if !slices.Equal(rebuilt, after) {
			t.Fatalf("%q to %q: %+v gives %q", before, after, hunks, rebuilt)
		}
	}
	large := strings.Split(strings.Repeat("x\n", 2100), "\n")
	if _, ok := LineHunks(slices.Concat([]string{"a"}, large, []string{"b"}), slices.Concat([]string{"c"}, large, []string{"d"})); ok {
		t.Error("a region past the limit is not compared")
	}
}

func TestSegmentsFollowTheRows(t *testing.T) {
	segments := SegmentsOf(10, []AppliedHunk{{"b", 6, 1, 3}, {"a", 1, 2, 1}})
	expected := []Segment{{1, 1, nil}, {1, 2, []string{"a"}}, {3, 3, nil}, {3, 1, []string{"b"}}, {3, 3, nil}}
	if !reflect.DeepEqual(segments, expected) {
		t.Fatalf("%+v", segments)
	}
	if ranges := RangesOf(segments); !reflect.DeepEqual(ranges, []OwnedRange{{1, 2, []string{"a"}}, {5, 8, []string{"b"}}}) {
		t.Errorf("%+v", ranges)
	}
	// Rows 4 and 5 became one row, which reaches into the rows of b.
	replaced := ReplaceRows(segments, Region{First: 4, BeforeEnd: 6, AfterEnd: 5}, []string{"c"})
	if !reflect.DeepEqual(replaced, []Segment{{1, 1, nil}, {1, 2, []string{"a"}}, {2, 2, nil}, {3, 2, []string{"c", "b"}}, {3, 3, nil}}) {
		t.Errorf("%+v", replaced)
	}
	// Rows inserted past the end belong to the last row.
	inserted := ReplaceRows([]Segment{{2, 2, nil}}, Region{First: 2, BeforeEnd: 2, AfterEnd: 4}, []string{"c"})
	if !reflect.DeepEqual(inserted, []Segment{{1, 1, nil}, {3, 1, []string{"c"}}}) {
		t.Errorf("%+v", inserted)
	}
	open := ReplaceRows([]Segment{{OpenEnded, OpenEnded, nil}}, Region{First: 3, BeforeEnd: 4, AfterEnd: 6}, []string{"a"})
	if len(open) != 3 || open[0].Length != 3 || !reflect.DeepEqual(open[1], Segment{3, 1, []string{"a"}}) {
		t.Errorf("%+v", open)
	}
}

func TestOwnedHunksShowEachChange(t *testing.T) {
	segments := []Segment{{1, 1, nil}, {2, 1, []string{"a", "b"}}, {1, 1, nil}, {0, 1, []string{"b"}}}
	hunks := OwnedHunks(segments, []string{"1\r", "2\r", "3\r", "4"}, []string{"1\r", "x\r", "y\r", "3\r"})
	if !reflect.DeepEqual(hunks, map[string]ShownHunk{"a": {2, "2", "x\ny"}, "b": {2, "2\n3\n4", "x\ny\n3"}}) {
		t.Errorf("%+v", hunks)
	}
	merged := BottomFirst([]OwnedRange{{5, 6, []string{"c"}}, {0, 2, []string{"a"}}, {2, 3, []string{"b", "a"}}})
	if !reflect.DeepEqual(merged, []OwnedRange{{5, 6, []string{"c"}}, {0, 3, []string{"a", "b"}}}) {
		t.Errorf("%+v", merged)
	}
}
