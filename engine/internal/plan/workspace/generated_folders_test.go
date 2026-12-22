package workspace

import (
	"path/filepath"
	"slices"
	"testing"
)

func TestMarkupListingLeavesOutGeneratedFoldersButNotSourceFoldersThatShareTheirNames(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{
		"src/page.html":                   "<img>",
		"packages/web/coverage/page.html": "<img>",
		"docs/_build/page.html":           "<img>",
		"site/page.html":                  "<img>",
		"apps/site/page.html":             "<img>",
		"src/out/page.html":               "<img>",
		"packages/api/htmlcov/index.html": "<img>",
	})
	planner := newPlanner(root, Options{Lister: newSystemLister(root)})
	payload := &MarkupPayload{}
	found := []string{}
	for _, file := range planner.markupFiles([]string{root}, isMarkupFile, "accessibility", payload) {
		relative, err := filepath.Rel(root, file)
		if err != nil {
			t.Fatal(err)
		}
		found = append(found, filepath.ToSlash(relative))
	}
	slices.Sort(found)
	if want := []string{"apps/site/page.html", "src/out/page.html", "src/page.html"}; !slices.Equal(found, want) {
		t.Errorf("markup files = %v, want %v", found, want)
	}
}
