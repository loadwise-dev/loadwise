package rootunused

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestRestoreListEntryWithoutChange(t *testing.T) {
	if RestoreListEntry(nil, nil) || RestoreListEntry(&MakePrivateFix{}, nil) {
		t.Fatal("a missing edit cannot remove a list entry")
	}
}

func TestRestoreListEntrySkipsSingleExports(t *testing.T) {
	const single, list = "export { first };", "export { second, third };"
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/a.ts", Path: "/a.ts"}, single+"\n"+list, core.ScriptKindTS)
	fix := &MakePrivateFix{Changes: []model.FixChange{{Line: 1, Before: single, After: "export { };"}}}
	if RestoreListEntry(fix, source) {
		t.Fatal("accepted a single export as a list removal")
	}
	fix.Changes[0] = model.FixChange{Line: 2, Before: list, After: "export { third };"}
	if !RestoreListEntry(fix, source) || fix.listEntry.NamedList.Index != 0 {
		t.Fatal("missed the following multi-entry export")
	}
}

func readExpected(t *testing.T, name string) string {
	t.Helper()
	text, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, text); err != nil {
		t.Fatal(err)
	}
	return compact.String()
}

// The expected JSON in testdata was recorded from the TypeScript engine on the same input.
func TestCheckUnusedModulesMatchesTheTypeScript(t *testing.T) {
	listBefore := "export { a, b, c };"
	spans := [][2]int{{9, 10}, {12, 13}, {15, 16}}
	listChange := func(after string) *model.FixChange {
		return &model.FixChange{File: "src/lib.ts", Line: 3, Before: listBefore, After: after}
	}
	library := model.ModuleUsage{Exports: []model.ExportedName{
		{Name: "used", Line: 1, Column: 14},
		{Name: "dead", Line: 2, Column: 14, UsedInModule: true, MakePrivate: &model.FixChange{File: "src/lib.ts", Line: 2, Before: "export const dead = 1;", After: "const dead = 1;"}},
		{Name: "a", Line: 3, Column: 10, Runtime: true, UsedInModule: true, MakePrivate: listChange("export { b, c };"), NamedList: &model.NamedExportListEntry{Spans: spans, Index: 0}},
		{Name: "c", Line: 3, Column: 16, Runtime: true, UsedInModule: true, MakePrivate: listChange("export { a, b };"), NamedList: &model.NamedExportListEntry{Spans: spans, Index: 2}},
		{Name: "T", Line: 4, Column: 13, ExposedBy: []string{"used"}},
		{Name: "hidden", Line: 5, Column: 1, ForwardsImportedType: true, MakePrivate: &model.FixChange{File: "src/lib.ts", Line: 5, Before: "x", After: "y"}},
		{Name: "U", Line: 6, Column: 1, NeedsCompiler: true, MakePrivate: &model.FixChange{File: "src/lib.ts", Line: 6, Before: "x", After: "y"}},
	}}
	mainUsage := model.ModuleUsage{}
	mainUsage.Imports = []model.ModuleImport{{To: "src/lib.ts", Names: model.ImportedNames{Names: []string{"used"}}}}
	mainUsage.Unresolved = []model.UnresolvedImport{{Specifier: "@ws/pkg/deep.js", Names: model.ImportedNames{All: true}}}
	orphan := model.ModuleUsage{Exports: []model.ExportedName{{Name: "z", Line: 1, Column: 1}}}
	barrel := model.ModuleUsage{Exports: []model.ExportedName{{Name: "q", Line: 1, Column: 1}}}
	barrel.Reexports = []model.ModuleReexport{{To: "src/orphan.ts", Pairs: []model.ReexportPair{{Exported: "z", Local: "z"}}}}
	workspaceFile := model.ModuleUsage{Exports: []model.ExportedName{{Name: "wsExport", Line: 1, Column: 1}}}
	input := UnusedModulesInput{
		Files:                []string{"src/lib.ts", "src/main.ts", "src/orphan.ts", "src/barrel.ts", "pkg/src/deep.ts"},
		Usages:               []model.ModuleUsage{library, mainUsage, orphan, barrel, workspaceFile},
		IsEntryPoint:         func(file string) bool { return file == "src/main.ts" },
		IsToolingFile:        func(string) bool { return false },
		WorkspacePackages:    jskit.NewMap[string, string](),
		IsPrivateApplication: func(string) bool { return true },
	}
	input.WorkspacePackages.Set("@ws/pkg", "pkg")
	findings := CheckUnusedModules(input)
	encoded, err := json.Marshal(findings)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != readExpected(t, "expected_modules.json") {
		t.Fatalf("findings = %s\nwant       %s", encoded, readExpected(t, "expected_modules.json"))
	}

	selected := jskit.NewSet[string]()
	for index, finding := range findings {
		finding.Set("id", "id"+string(rune('0'+index)))
		if _, hasFix := finding.Get("fix"); hasFix {
			selected.Add("id" + string(rune('0'+index)))
		}
	}
	ShareListRemovals(findings, selected)
	fixes := []any{}
	for _, finding := range findings {
		fix, _ := finding.Get("fix")
		fixes = append(fixes, fix)
	}
	encoded, err = json.Marshal(fixes)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != readExpected(t, "expected_shared_fixes.json") {
		t.Fatalf("fixes = %s\nwant    %s", encoded, readExpected(t, "expected_shared_fixes.json"))
	}
}
