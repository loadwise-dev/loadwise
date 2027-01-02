package rootunused

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

const reachLoader = "tool/src/load.ts"

// reachReason is the context of the unused file in a project of the packages tool, app (which uses tool) and web.
func reachReason(file string, usage model.ModuleUsage, loads ...string) string {
	loader := model.ModuleUsage{DynamicUnresolved: []model.DynamicLoadSite{{Line: 7, Paths: loads}}}
	for _, finding := range CheckUnusedModules(UnusedModulesInput{
		Files:         []string{reachLoader, file},
		Usages:        []model.ModuleUsage{loader, usage},
		IsEntryPoint:  func(name string) bool { return name == reachLoader },
		IsToolingFile: func(string) bool { return false },
		PackageReach: func() PackageReach {
			return PackageReach{
				PackageOf: func(name string) string { return name[:strings.IndexByte(name, '/')] },
				Loads:     func(importer, target string) bool { return importer == target || importer == "app" && target == "tool" },
			}
		},
	}) {
		if finding.File() == file {
			return finding.String("contextualReason")
		}
	}
	return "not reported"
}

func TestDynamicLoadReachesWhatItsPathCanName(t *testing.T) {
	for _, example := range []struct {
		file    string
		loads   []string
		reached bool
	}{
		{"tool/src/lost.ts", []string{"*"}, true},
		{"app/lost.ts", []string{"*"}, true},
		{"web/lost.ts", []string{"*"}, false},
		{"tool/src/lost.ts", []string{}, false},
		{"tool/src/lost.ts", []string{"*/package.json"}, false},
		{"tool/jobs/lost.ts", []string{"*/jobs/*"}, true},
		{"tool/src/lost.ts", []string{"*/jobs/*"}, false},
		{"tool/src/plugin/index.ts", []string{"*/plugin"}, true},
		{"tool/src/plugin/lost.ts", []string{"*/plugin"}, false},
		{"web/jobs/lost.ts", []string{"./web/jobs/*"}, true},
		{"web/jobs2/lost.ts", []string{"./web/jobs/*"}, false},
		{"web/icons/lost.ts", []string{"./web/icons/*.svg"}, false},
	} {
		if reason := reachReason(example.file, model.ModuleUsage{}, example.loads...); strings.Contains(reason, reachLoader+":7") != example.reached {
			t.Errorf("%s with %q: reason = %q", example.file, example.loads, reason)
		}
	}
}

func TestDynamicLoadCannotTakeAType(t *testing.T) {
	const file = "tool/src/types.ts"
	typeOnly := model.ExportedName{Name: "Row", Line: 1, TypeOnly: true}
	value := model.ExportedName{Name: "rows", Line: 2}
	if reason := reachReason(file, model.ModuleUsage{OnlyTypes: true, Exports: []model.ExportedName{typeOnly}}, "*"); reason != "" {
		t.Errorf("a file of types: %q", reason)
	}
	if reason := reachReason(file, model.ModuleUsage{Exports: []model.ExportedName{typeOnly}}, "*"); reason == "" {
		t.Error("a file of types that also runs lost its context")
	}
	if reason := reachReason(file, model.ModuleUsage{Exports: []model.ExportedName{typeOnly, value}}, "*"); reason == "" {
		t.Error("a file with a value lost its context")
	}
}

func TestUnresolvedImportCoversWhatItCanName(t *testing.T) {
	for _, example := range []struct {
		importer, specifier, file string
		covered                   bool
	}{
		{"web/main.ts", "@/plugins/translate", "web/src/plugins/translate.ts", true},
		{"web/main.ts", "@/plugins/translate", "web/src/plugins/other.ts", true},
		{"web/main.ts", "@/plugins/translate", "web/src/pages/orders.ts", false},
		{"web/main.ts", "~/polyfill", "web/src/polyfill/index.ts", true},
		{"web/main.ts", "~/polyfill", "web/src/orders.ts", false},
		{"web/main.ts", "#orders", "web/src/total.ts", true},
		{"tools/release/index.js", "../..", "web/src/total.ts", true},
		{"tools/release/task/index.js", "../..", "web/src/total.ts", false},
		{"tools/release/task/index.js", "../..", "tools/total.ts", true},
		{"web/src/main.ts", "./generated", "web/src/pages/orders.ts", true},
		{"web/src/main.ts", "../package", "web/src/pages/orders.ts", false},
		{"web/src/main.ts", "../packages", "web/src/pages/orders.ts", true},
	} {
		importer := model.ModuleUsage{DeclarationUsage: model.DeclarationUsage{Unresolved: []model.UnresolvedImport{{Specifier: example.specifier}}}}
		for _, finding := range CheckUnusedModules(UnusedModulesInput{
			Files:         []string{example.importer, example.file},
			Usages:        []model.ModuleUsage{importer, {}},
			IsEntryPoint:  func(name string) bool { return name == example.importer },
			IsToolingFile: func(string) bool { return false },
		}) {
			if reason := finding.String("contextualReason"); (reason != "") != example.covered {
				t.Errorf("%s in %s for %s: %q", example.specifier, example.importer, example.file, reason)
			}
		}
	}
}

func TestImportThroughTheNameOfAFolderCoversItsNames(t *testing.T) {
	for _, example := range []struct {
		importer, specifier, export string
		covered                     bool
	}{
		{"app/src/main.ts", "app-utils/query", "read", true},
		{"app/src/main.ts", "@utils/query.js", "read", true},
		{"app/src/main.ts", "app-utils/query", "write", false},
		{"app/src/main.ts", "app-utils/other", "read", false},
		{"app/src/main.ts", "installed/query", "read", false},
		{"web/src/main.ts", "app-utils/query", "read", false},
	} {
		const file = "app/src/utils/query.ts"
		importer := model.ModuleUsage{DeclarationUsage: model.DeclarationUsage{
			Imports:    []model.ModuleImport{{To: file, Names: model.ImportedNames{Names: []string{"other"}}}},
			Unresolved: []model.UnresolvedImport{{Specifier: example.specifier, Names: model.ImportedNames{Names: []string{"read"}}}},
		}}
		for _, finding := range CheckUnusedModules(UnusedModulesInput{
			Files:         []string{example.importer, file},
			Usages:        []model.ModuleUsage{importer, {Exports: []model.ExportedName{{Name: example.export, Line: 1}}}},
			IsEntryPoint:  func(name string) bool { return name == example.importer },
			IsToolingFile: func(string) bool { return false },
			PackageReach: func() PackageReach {
				return PackageReach{
					PackageOf: func(name string) string { return name[:strings.IndexByte(name, '/')] },
					Declares:  func(specifier string) bool { return strings.HasPrefix(specifier, "installed/") },
				}
			},
		}) {
			if reason := finding.String("contextualReason"); (reason != "") != example.covered {
				t.Errorf("%s of %s from %s: %q", example.export, example.specifier, example.importer, reason)
			}
		}
	}
}

func TestDynamicLoadOfAToolReachesTheFolderItNames(t *testing.T) {
	const tool, file = "build/copy.js", "config/env.local.js"
	for path, reached := range map[string]bool{"./config/env.*": true, "*/config/*": false, "*": false, "./*": false} {
		site := model.DynamicLoadSite{Line: 3, Paths: []string{path}}
		for _, finding := range CheckUnusedModules(UnusedModulesInput{
			Files:         []string{tool, file},
			Usages:        []model.ModuleUsage{{DynamicUnresolved: []model.DynamicLoadSite{site}}, {}},
			IsEntryPoint:  func(name string) bool { return name == tool },
			IsToolingFile: func(name string) bool { return name == tool },
		}) {
			if reason := finding.String("contextualReason"); (reason != "") != reached {
				t.Errorf("%s: reason = %q", path, reason)
			}
		}
	}
}

func TestNameThatManyFilesExportIsAConvention(t *testing.T) {
	unexplained := func(count int) int {
		main := model.ModuleUsage{}
		files, usages := []string{"main.ts"}, []model.ModuleUsage{main}
		for number := range count {
			file := fmt.Sprintf("store%d.ts", number)
			usages[0].Imports = append(usages[0].Imports, model.ModuleImport{To: file, Names: model.ImportedNames{Names: []string{"store"}}})
			files = append(files, file)
			usages = append(usages, model.ModuleUsage{Exports: []model.ExportedName{{Name: "selectors", Line: 1}, {Name: "Props", Line: 3, TypeOnly: true}, {Name: fmt.Sprintf("total%d", number), Line: 2}}})
		}
		left := 0
		for _, finding := range CheckUnusedModules(UnusedModulesInput{
			Files: files, Usages: usages,
			IsEntryPoint:  func(name string) bool { return name == "main.ts" },
			IsToolingFile: func(string) bool { return false },
		}) {
			if finding.String("contextualReason") == "" {
				left++
			}
		}
		return left
	}
	if left := unexplained(conventionFiles); left != 2*conventionFiles {
		t.Errorf("%d findings without a reason, want the types and the names of one file", left)
	}
	if left := unexplained(conventionFiles - 1); left != 3*(conventionFiles-1) {
		t.Errorf("%d findings without a reason, want all", left)
	}
}

func TestPatternOfALibraryNamesItsFiles(t *testing.T) {
	const file = "server/entity/order.ts"
	for _, example := range []struct {
		importer, pattern string
		named             bool
	}{
		{"server/data.ts", "server/entity/**/*.ts", true},
		{"server/data.ts", "./entity/*{.ts,.js}", true},
		{"server/data.ts", "server/job/**/*.ts", false},
		{"server/data.ts", "server/**/*.ts", false},
		{"server/data.ts", "server/entity/**/*.tsx", false},
		{"server/data.ts", "server/entity/**/*.js", true},
		{"server/data.ts", "server/entity/*.sub.ts", false},
		{"eslint.config.js", "server/entity/**/*.ts", false},
	} {
		for _, finding := range CheckUnusedModules(UnusedModulesInput{
			Files:         []string{example.importer, file},
			Usages:        []model.ModuleUsage{{FilePatterns: []model.FilePattern{{Line: 3, Pattern: example.pattern}}}, {}},
			IsEntryPoint:  func(name string) bool { return name == example.importer },
			IsToolingFile: func(name string) bool { return name == "eslint.config.js" },
		}) {
			if reason := finding.String("contextualReason"); (reason != "") != example.named {
				t.Errorf("%s in %s: reason = %q", example.pattern, example.importer, reason)
			}
		}
	}
}

func TestLibraryPatternsMatchIndexFilenames(t *testing.T) {
	const importer = "server/data.ts"
	const file = "server/entity/order.entity/index.ts"
	for pattern, matches := range map[string]bool{
		"server/entity/**/index.ts": true,
		"server/entity/**/index.js": true,
		"server/entity/*.entity.ts": false,
	} {
		findings := CheckUnusedModules(UnusedModulesInput{
			Files:         []string{importer, file},
			Usages:        []model.ModuleUsage{{FilePatterns: []model.FilePattern{{Line: 3, Pattern: pattern}}}, {}},
			IsEntryPoint:  func(name string) bool { return name == importer },
			IsToolingFile: func(string) bool { return false },
		})
		if len(findings) != 1 || findings[0].File() != file || (findings[0].String("contextualReason") != "") != matches {
			t.Errorf("pattern %q: expected match %t for %s, got %v", pattern, matches, file, findings)
		}
	}
}

func TestImportThroughTheNameOfAFolderCoversAFileWithItsNames(t *testing.T) {
	const file = "app/src/utils/query.ts"
	for _, example := range []struct {
		taken   model.ImportedNames
		covered bool
	}{
		{model.ImportedNames{Names: []string{"read"}}, true},
		{model.ImportedNames{All: true}, true},
		{model.ImportedNames{}, true},
		{model.ImportedNames{Names: []string{"mergeProps"}}, false},
	} {
		importer := model.ModuleUsage{DeclarationUsage: model.DeclarationUsage{
			Unresolved: []model.UnresolvedImport{{Specifier: "@parts/query", Names: example.taken}},
		}}
		for _, finding := range CheckUnusedModules(UnusedModulesInput{
			Files:         []string{"app/src/main.ts", file},
			Usages:        []model.ModuleUsage{importer, {Exports: []model.ExportedName{{Name: "read", Line: 1}}}},
			IsEntryPoint:  func(name string) bool { return name != file },
			IsToolingFile: func(string) bool { return false },
			PackageReach: func() PackageReach {
				return PackageReach{PackageOf: func(string) string { return "app" }, Declares: func(string) bool { return false }}
			},
		}) {
			if reason := finding.String("contextualReason"); (reason != "") != example.covered {
				t.Errorf("import of %+v: %q", example.taken, reason)
			}
		}
	}
}
