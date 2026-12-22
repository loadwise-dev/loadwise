package workspace

import (
	"path/filepath"
	"strings"
	"testing"
)

// skippingLister is a listing that could not read one folder.
type skippingLister struct {
	Lister
	directory string
}

func (lister skippingLister) List(request ListRequest) (Listing, error) {
	listing, err := lister.Lister.List(request)
	if request.CollectSkipped {
		listing.SkippedFiles = []SkippedFile{{File: lister.directory, Reason: "Could not list directory (EPERM)"}}
		listing.Notes = []string{"Note: the folder was skipped"}
	}
	return listing, err
}

func TestMarkupListingKeepsSkippedFoldersAndOversizedAstro(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{
		"package.json":  `{"name":"fixture","dependencies":{"astro":"5"}}`,
		"tsconfig.json": `{"include":["src"]}`,
		"src/a.ts":      "export const a = 1;\n",
		"src/Big.astro": strings.Repeat(" ", 1<<20+1),
	})
	lister := skippingLister{newSystemLister(root), filepath.Join(root, "src", "locked")}
	target, err := Discover(root, Options{Project: ".", Checkers: []string{"perf", "a11y"}, Lister: lister})
	if err != nil {
		t.Fatal(err)
	}
	markup := target.Source.AccessibilityMarkup
	if markup == nil || len(markup.Skipped) != 1 || markup.Skipped[0].File != "src/locked" {
		t.Fatalf("skipped = %+v", markup)
	}
	errors := []string{}
	for _, message := range markup.AstroErrors {
		errors = append(errors, message)
	}
	if len(errors) != 1 || errors[0] != "Astro source exceeds the 1 MiB size limit" {
		t.Fatalf("astro errors = %q", errors)
	}
}

func TestSourceReplayFailureLeavesTheOtherChildren(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, map[string]string{
		"package.json":     `{"name":"fixture"}`,
		"tsconfig.json":    `{"files":[],"references":[{"path":"./folder.json"}]}`,
		"folder.json/keep": "",
		"src/a.ts":         "export const a = 1;\n",
	})
	target, err := Discover(root, Options{Project: ".", Checkers: []string{"perf", "rel", "maint"}, Lister: newSystemLister(root)})
	if err != nil {
		t.Fatal(err)
	}
	want := "No tsconfig.json or jsconfig.json in " + filepath.ToSlash(root) + "/folder.json. Pass source files explicitly."
	if target.SourceError != want || len(target.Children) == 0 {
		t.Fatalf("source error = %q, children = %d", target.SourceError, len(target.Children))
	}
}
