package analysismodule

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// unusedIn are the files with an unused export or without an import, in a project whose main file imports `total`.
func unusedIn(t *testing.T, library string) map[string]bool {
	t.Helper()
	newFS := func() vfs.FS {
		owner := &preparationFS{FS: vfstest.FromMap(map[string]string{
			"/repo/package.json":  `{"name":"app","private":true,"main":"src/main.ts"}`,
			"/repo/src/main.ts":   "import { total } from './lib';\ntotal();\n",
			"/repo/src/lib.ts":    library,
			"/repo/src/helper.ts": "export function helped() {}\n",
		}, true)}
		return owner.withProgram()
	}
	files := newFS()
	result, err := Scan(files, ScanHost{
		WorkerLimit: 1, NewWorkerFS: newFS, WithoutGit: true,
		NoteOnce: func(string, string) {}, NoteFlowSkips: func([]model.SkippedFile) {},
		RecordUnparsedFile: func(skipped *[]model.SkippedFile, _ string, _ []model.UnparsedError, describe func(int) (model.SkippedFile, string)) {
			file, _ := describe(0)
			*skipped = append(*skipped, file)
		},
		LanguageOf: func(string) (string, bool) { return "", false },
		CreateResolver: func(root string, sources, declarations []string) model.ModuleResolver {
			return maintinputs.CreateResolver(files, root, sources, declarations, nil)
		},
	}, "/repo", model.MaintainabilityPolicy{}, model.ScanOptions{})
	if err != nil {
		t.Fatal(err)
	}
	reported := map[string]bool{}
	for _, finding := range result.Findings {
		if finding.RuleID() == "unused-export" || finding.RuleID() == "unreferenced-file" {
			reported[finding.File()] = true
		}
	}
	return reported
}

func TestNothingIsUnusedInAFileThatDoesNotParse(t *testing.T) {
	const useHelper = "import { helped } from './helper';\nhelped();\n"
	for _, library := range []string{
		useHelper + "export function ( {{{ ",
		useHelper + "export function total() { return 1; }\nexport const next = \n",
	} {
		if reported := unusedIn(t, library); len(reported) != 0 {
			t.Errorf("%q: reported in %v", library, reported)
		}
	}
	if reported := unusedIn(t, useHelper+"export function total() { return 1; }\nexport const next = 2\n"); !reported["src/lib.ts"] {
		t.Error("the unused export of a file that parses is lost")
	}
	if reported := unusedIn(t, "export function total() { return 1; }\nexport const next = \n"); !reported["src/helper.ts"] {
		t.Error("the unused file beside a file that does not parse is lost")
	}
}
