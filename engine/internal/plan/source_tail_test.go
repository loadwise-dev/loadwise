package plan

import (
	"slices"
	"testing"
)

func TestPreferListedListsOnlyWhatWasNotListedAhead(t *testing.T) {
	asked := []string{}
	filesIn := preferListed(func() map[string][]string { return map[string][]string{"ahead": {"a.js"}} },
		func(directory string) []string {
			asked = append(asked, directory)
			return []string{"b.js"}
		})
	if got := filesIn("ahead"); !slices.Equal(got, []string{"a.js"}) {
		t.Fatalf("listed ahead: %v", got)
	}
	if got := filesIn("other"); !slices.Equal(got, []string{"b.js"}) || !slices.Equal(asked, []string{"other"}) {
		t.Fatalf("listed on demand: %v, asked %v", got, asked)
	}
}
