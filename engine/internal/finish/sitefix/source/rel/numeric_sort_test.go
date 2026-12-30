package rel

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestNumericSortFix(t *testing.T) {
	sourcetest.RunSiteCases(t, "numeric-array-default-sort", Builders()["numeric-array-default-sort"], []sourcetest.SiteCase{
		{
			Name:          "sort",
			File:          "scores.ts",
			Code:          "const ordered = scores.sort();\n",
			Target:        "scores.sort()",
			Want:          "const ordered = scores.sort((a, b) => a - b);\n",
			RequireReview: true,
		},
		{
			Name:          "reported method on a chained call",
			File:          "scores.ts",
			Code:          "const ordered = scores.slice().sort();\n",
			Target:        "sort()",
			Want:          "const ordered = scores.slice().sort((a, b) => a - b);\n",
			RequireReview: true,
		},
		{
			Name:          "toSorted",
			File:          "scores.ts",
			Code:          "const ordered = scores.toSorted();\n",
			Target:        "scores.toSorted()",
			Want:          "const ordered = scores.toSorted((a, b) => a - b);\n",
			RequireReview: true,
		},
		{
			Name:          "reported toSorted method",
			File:          "scores.ts",
			Code:          "const ordered = scores.toSorted();\n",
			Target:        "toSorted()",
			Want:          "const ordered = scores.toSorted((a, b) => a - b);\n",
			RequireReview: true,
		},
		{
			Name:          "optional chain",
			File:          "scores.ts",
			Code:          "const ordered = scores?.sort();\n",
			Target:        "scores?.sort()",
			Want:          "const ordered = scores?.sort((a, b) => a - b);\n",
			RequireReview: true,
		},
		{
			Name:          "reported optional chain method",
			File:          "scores.ts",
			Code:          "const ordered = scores?.sort();\n",
			Target:        "sort()",
			Want:          "const ordered = scores?.sort((a, b) => a - b);\n",
			RequireReview: true,
		},
		{
			Name:          "opening parenthesis in a leading line comment",
			File:          "scores.ts",
			Code:          "const ordered = scores.sort // (ascending)\n  ();\n",
			Target:        "scores.sort //",
			Want:          "const ordered = scores.sort // (ascending)\n  ((a, b) => a - b);\n",
			RequireReview: true,
		},
		{
			Name:          "opening parenthesis in a leading block comment",
			File:          "scores.ts",
			Code:          "const ordered = scores.toSorted /* (ascending) */ ();\n",
			Target:        "toSorted /*",
			Want:          "const ordered = scores.toSorted /* (ascending) */ ((a, b) => a - b);\n",
			RequireReview: true,
		},
		{
			Name:   "already has comparator",
			File:   "scores.ts",
			Code:   "const ordered = scores.sort((a, b) => b - a);\n",
			Target: "scores.sort((a, b) => b - a)",
		},
		{
			Name:   "spread may supply comparator",
			File:   "scores.ts",
			Code:   "const ordered = scores.sort(...options);\n",
			Target: "sort(",
		},
		{
			Name:   "unrelated property in receiver",
			File:   "scores.ts",
			Code:   "const ordered = report.scores.sort();\n",
			Target: "scores",
		},
		{
			Name:   "comment inside parens",
			File:   "scores.ts",
			Code:   "const ordered = scores.sort(/* default */);\n",
			Target: "scores.sort(/* default */)",
		},
		{
			Name:   "incomplete call",
			File:   "scores.ts",
			Code:   "const ordered = scores.sort(\n",
			Target: "sort(",
		},
		{
			Name:   "different method",
			File:   "scores.ts",
			Code:   "const ordered = scores.reverse();\n",
			Target: "scores.reverse()",
		},
	})
}
