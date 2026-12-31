package finish

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

func TestLocaleRanksOrderNamesAsLocaleCompareDoes(t *testing.T) {
	// The last two are one name to localeCompare: composed and decomposed letters.
	names := []string{"src/b.ts", "src/A.ts", "src/a.ts", "", "src/_x.ts", "src/a.ts", "src/a-b.ts", "\u00e9.ts", "e\u0301.ts"}
	findings := make([]*jsv.Object, len(names))
	for index, name := range names {
		findings[index] = jsv.NewObject(jsv.Member{Key: "file", Value: name})
	}
	ranks := localeRanks(slices.Clone(findings), func(finding *jsv.Object) string { return finding.Str("file") })
	for _, left := range names {
		for _, right := range names {
			if got, want := sign(float64(ranks[left]-ranks[right])), jskit.LocaleCompare(left, right); got != want {
				t.Errorf("%q against %q: %d, want %d", left, right, got, want)
			}
		}
	}
	if ranks := localeRanks(nil, nil); len(ranks) != 0 {
		t.Errorf("no findings have ranks %v", ranks)
	}
}
