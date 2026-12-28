package plan

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
)

func TestALimitedScanKeepsOnlyTheUnreadableFoldersInItsScope(t *testing.T) {
	root := t.TempDir()
	for _, testCase := range []struct{ scope, want []string }{
		{scope: []string{"src/changed/deep/a.ts", "src/other.ts"}, want: []string{"src/changed"}},
		{scope: []string{"packages/a"}, want: []string{"packages/a/locked"}},
		{scope: []string{"docs"}, want: []string{}},
	} {
		coverage := &files.Coverage{}
		for _, folder := range []string{"src/changed", "src/other", "packages/a/locked", "packages/ab"} {
			coverage.SkippedFiles = append(coverage.SkippedFiles, files.SkippedFile{File: filepath.Join(root, filepath.FromSlash(folder))})
		}
		keepFoldersOf(coverage, root, testCase.scope)
		kept := []string{}
		for _, skipped := range coverage.SkippedFiles {
			relative, _ := filepath.Rel(root, skipped.File)
			kept = append(kept, filepath.ToSlash(relative))
		}
		if !slices.Equal(kept, testCase.want) {
			t.Errorf("scope %v kept %v, want %v", testCase.scope, kept, testCase.want)
		}
	}
}
