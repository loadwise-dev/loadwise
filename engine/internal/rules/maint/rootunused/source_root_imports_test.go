package rootunused

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func TestImportsFromASourceFolder(t *testing.T) {
	unresolved := func(names ...string) model.ModuleUsage {
		usage := model.ModuleUsage{}
		for _, specifier := range names {
			usage.Unresolved = append(usage.Unresolved, model.UnresolvedImport{Specifier: specifier, Names: model.ImportedNames{Names: []string{"used"}}})
		}
		return usage
	}
	exports := model.ModuleUsage{Exports: []model.ExportedName{{Name: "used", Line: 1, Column: 1}, {Name: "spare", Line: 2, Column: 1}}}
	input := UnusedModulesInput{
		Files: []string{
			"web/src/main.ts", "web/src/common/form/index.ts", "web/src/common/store.ts", "web/src/pages/form.ts",
			"web/src/common/charts.ts", "web/src/common/events.ts", "admin/src/common/store.ts", "web/src/common/lost-form.ts",
			"web/src/common/card.ts", "web/src/common/other/index.ts", "web/src/common/card/index.ts",
		},
		Usages: []model.ModuleUsage{
			unresolved("form", "store.js", "charts", "events", "absent/lost-form", "card/index.js", "index"), exports, exports, exports, exports, exports, exports, exports,
			exports, exports, exports,
		},
		IsEntryPoint:  func(file string) bool { return file == "web/src/main.ts" },
		IsToolingFile: func(string) bool { return false },
		PackageReach: func() PackageReach {
			return PackageReach{
				PackageOf: func(file string) string { return strings.Split(file, "/")[0] },
				Loads:     func(string, string) bool { return false },
				Declares:  func(specifier string) bool { return specifier == "charts" },
			}
		},
	}
	reported := map[string][]string{}
	for _, finding := range CheckUnusedModules(input) {
		reported[finding.File()] = append(reported[finding.File()], finding.String("exportName"))
	}
	for file, want := range map[string]string{
		"web/src/common/form/index.ts":  "spare",
		"web/src/common/store.ts":       "spare",
		"web/src/common/card/index.ts":  "spare",
		"web/src/common/card.ts":        "",
		"web/src/common/other/index.ts": "",
		// Not from the folder the other imports use, a dependency, a Node module, another package and half a path.
		"web/src/pages/form.ts":       "",
		"web/src/common/charts.ts":    "",
		"web/src/common/events.ts":    "",
		"admin/src/common/store.ts":   "",
		"web/src/common/lost-form.ts": "",
	} {
		if got := reported[file]; len(got) != 1 || got[0] != want {
			t.Errorf("%s: reported %q, want %q", file, got, want)
		}
	}
	input.PackageReach = nil
	if findings := CheckUnusedModules(input); len(findings) != len(input.Files)-1 {
		t.Errorf("without packages every file is unreferenced, got %d", len(findings))
	}
}
