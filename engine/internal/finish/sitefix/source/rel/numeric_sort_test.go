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
			Name:          "toSorted",
			File:          "scores.ts",
			Code:          "const ordered = scores.toSorted();\n",
			Target:        "scores.toSorted()",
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
			Name:   "already has comparator",
			File:   "scores.ts",
			Code:   "const ordered = scores.sort((a, b) => b - a);\n",
			Target: "scores.sort((a, b) => b - a)",
		},
		{
			Name:   "comment inside parens",
			File:   "scores.ts",
			Code:   "const ordered = scores.sort(/* default */);\n",
			Target: "scores.sort(/* default */)",
		},
		{
			Name:   "different method",
			File:   "scores.ts",
			Code:   "const ordered = scores.reverse();\n",
			Target: "scores.reverse()",
		},
	})
}
