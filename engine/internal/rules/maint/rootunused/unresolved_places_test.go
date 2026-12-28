package rootunused

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func TestImportThroughANameCoversTheFilesItCanStandFor(t *testing.T) {
	const importer = "tests/total.test.ts"
	for name, example := range map[string]struct {
		specifier, file string
		covered         bool
	}{
		"alias of the root":              {"shop/modules/cart/total", "modules/cart/total.ts", true},
		"another path":                   {"shop/modules/cart/total", "modules/order/total.ts", false},
		"folder of another package":      {"@common/cart/total", "common/src/cart/total.ts", true},
		"one name in another package":    {"@common/total", "common/src/total.ts", false},
		"installed package":              {"installed/cart/total", "common/src/cart/total.ts", false},
		"build output of a package":      {"local-common/total", "common/total.ts", true},
		"other module of such a package": {"local-common/rates", "common/total.ts", false},
	} {
		usage := model.ModuleUsage{DeclarationUsage: model.DeclarationUsage{
			Unresolved: []model.UnresolvedImport{{Specifier: example.specifier, Names: model.ImportedNames{Names: []string{"total"}}}},
		}}
		for _, finding := range CheckUnusedModules(UnusedModulesInput{
			Files:         []string{importer, example.file},
			Usages:        []model.ModuleUsage{usage, {Exports: []model.ExportedName{{Name: "total", Line: 1}}}},
			IsEntryPoint:  func(file string) bool { return file == importer },
			IsToolingFile: func(string) bool { return false },
			PackageReach: func() PackageReach {
				return PackageReach{
					PackageOf: func(file string) string {
						if strings.HasPrefix(file, "common/") {
							return "common"
						}
						return "."
					},
					Declares: func(specifier string) bool {
						return strings.HasPrefix(specifier, "installed/") || strings.HasPrefix(specifier, "local-common/")
					},
					OfLocalPackage: func(specifier string) (string, bool) { return strings.CutPrefix(specifier, "local-common/") },
				}
			},
		}) {
			if reason := finding.String("contextualReason"); (reason != "") != example.covered {
				t.Errorf("%s: reason = %q", name, reason)
			}
		}
	}
}

func TestDynamicLoadReachesThePackagesThatUseItThroughAnother(t *testing.T) {
	for file, reached := range map[string]bool{"app/src/lost.ts": true, "web/src/lost.ts": false} {
		loader := model.ModuleUsage{DynamicUnresolved: []model.DynamicLoadSite{{Line: 7, Paths: []string{"*"}}}}
		for _, finding := range CheckUnusedModules(UnusedModulesInput{
			Files:         []string{reachLoader, file},
			Usages:        []model.ModuleUsage{loader, {}},
			IsEntryPoint:  func(name string) bool { return name == reachLoader },
			IsToolingFile: func(string) bool { return false },
			PackageReach: func() PackageReach {
				return PackageReach{
					PackageOf: func(name string) string { return name[:strings.IndexByte(name, '/')] },
					Loads:     func(importer, target string) bool { return importer == target },
					Uses:      func(name, used string) bool { return name == "app" && used == "tool" },
				}
			},
		}) {
			if reason := finding.String("contextualReason"); (reason != "") != reached {
				t.Errorf("%s: reason = %q", file, reason)
			}
		}
	}
}
