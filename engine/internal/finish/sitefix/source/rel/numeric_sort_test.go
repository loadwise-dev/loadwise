package rel

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestNumericSortFix(t *testing.T) {
	const ruleID = "numeric-array-default-sort"
	reviewed := func(name, beforeArguments, target string) sourcetest.SiteCase {
		statement := "const ordered = " + beforeArguments
		return sourcetest.SiteCase{
			Name:          name,
			File:          "scores.ts",
			Code:          statement + "();\n",
			Target:        target,
			Want:          statement + "((a, b) => a - b);\n",
			RequireReview: true,
		}
	}
	sourcetest.RunSiteCases(t, ruleID, Builders()[ruleID], []sourcetest.SiteCase{
		reviewed("sort", "scores.sort", "scores.sort()"),
		reviewed("reported method on a chained call", "scores.slice().sort", "sort()"),
		reviewed("toSorted", "scores.toSorted", "scores.toSorted()"),
		reviewed("reported toSorted method", "scores.toSorted", "toSorted()"),
		reviewed("optional chain", "scores?.sort", "scores?.sort()"),
		reviewed("reported optional chain method", "scores?.sort", "sort()"),
		reviewed("opening parenthesis in a leading line comment", "scores.sort // (ascending)\n  ", "scores.sort //"),
		reviewed("opening parenthesis in a leading block comment", "scores.toSorted /* (ascending) */ ", "toSorted /*"),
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
