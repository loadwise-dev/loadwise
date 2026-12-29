package rel

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
)

func TestNumericSortFix(t *testing.T) {
	builder := Builders()["numeric-array-default-sort"]
	cases := []struct {
		name   string
		code   string
		target string
		want   string
	}{
		{
			name:   "sort",
			code:   "const ordered = scores.sort();\n",
			target: "scores.sort()",
			want:   "const ordered = scores.sort((a, b) => a - b);\n",
		},
		{
			name:   "toSorted",
			code:   "const ordered = scores.toSorted();\n",
			target: "scores.toSorted()",
			want:   "const ordered = scores.toSorted((a, b) => a - b);\n",
		},
		{
			name:   "optional chain",
			code:   "const ordered = scores?.sort();\n",
			target: "scores?.sort()",
			want:   "const ordered = scores?.sort((a, b) => a - b);\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file := sitefix.NewFile("scores.ts", "/project/scores.ts", tc.code, nil)
			offset := strings.Index(tc.code, tc.target)
			res := builder(sitefix.Input{
				Finding: jsv.NewObject(jsv.Member{Key: "ruleId", Value: "numeric-array-default-sort"}),
				File:    file,
				Node:    sitefix.NodeAt(file, offset),
				Offset:  offset,
			})
			if res == nil {
				t.Fatal("expected fix result, got nil")
			}
			if !res.RequiresReview {
				t.Error("expected RequiresReview = true")
			}
			if got := sitefix.ApplyEdits(tc.code, res.Edits); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNumericSortFix_Guards(t *testing.T) {
	builder := Builders()["numeric-array-default-sort"]
	cases := []struct {
		name   string
		code   string
		target string
	}{
		{
			name:   "already has comparator",
			code:   "const ordered = scores.sort((a, b) => b - a);\n",
			target: "scores.sort((a, b) => b - a)",
		},
		{
			name:   "comment inside parens",
			code:   "const ordered = scores.sort(/* default */);\n",
			target: "scores.sort(/* default */)",
		},
		{
			name:   "different method",
			code:   "const ordered = scores.reverse();\n",
			target: "scores.reverse()",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			file := sitefix.NewFile("scores.ts", "/project/scores.ts", tc.code, nil)
			offset := strings.Index(tc.code, tc.target)
			if got := builder(sitefix.Input{
				Finding: jsv.NewObject(jsv.Member{Key: "ruleId", Value: "numeric-array-default-sort"}),
				File:    file,
				Node:    sitefix.NodeAt(file, offset),
				Offset:  offset,
			}); got != nil {
				t.Errorf("expected nil for %q, got %+v", tc.name, got)
			}
		})
	}
}
