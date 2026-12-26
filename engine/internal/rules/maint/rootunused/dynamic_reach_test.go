package rootunused

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// reachReasons returns the context of each unused file of a project with these files, where every load.ts has a dynamic
// import that names no folder, and how often the packages were read.
func reachReasons(files ...string) (map[string]string, int) {
	usages := make([]model.ModuleUsage, len(files))
	for position, file := range files {
		if strings.HasSuffix(file, "load.ts") {
			usages[position].DynamicUnresolved = []model.DynamicLoadSite{{Line: 7}}
		}
	}
	asked := 0
	reasons := map[string]string{}
	for _, finding := range CheckUnusedModules(UnusedModulesInput{
		Files:         files,
		Usages:        usages,
		IsEntryPoint:  func(file string) bool { return strings.HasSuffix(file, "load.ts") },
		IsToolingFile: func(string) bool { return false },
		PackageReach: func() PackageReach {
			asked++
			return PackageReach{
				PackageOf: func(file string) string { return file[:strings.LastIndexByte(file, '/')] },
				Loads: func(importer, target string) bool {
					return importer == target || importer == "examples/box" && target == "kit"
				},
			}
		},
	}) {
		reasons[finding.File()] = finding.String("contextualReason")
	}
	return reasons, asked
}

func TestDynamicLoadOfTheProductReachesEveryPackage(t *testing.T) {
	for _, loader := range []string{"tool/load.ts", "web/src/contest/load.ts", "packages/latest/load.ts", "packages/documents/load.ts"} {
		reasons, asked := reachReasons(loader, "web/lost.ts", "examples/box/lost.ts")
		for _, file := range []string{"web/lost.ts", "examples/box/lost.ts"} {
			if !strings.Contains(reasons[file], loader+":7") {
				t.Errorf("%s with %s: reason = %q", file, loader, reasons[file])
			}
		}
		if asked != 0 {
			t.Error("the packages are read for a load that reaches everything")
		}
	}
}

func TestDynamicLoadOutsideTheProductStaysInItsPackage(t *testing.T) {
	reasons, asked := reachReasons("examples/box/load.ts", "examples/box/lost.ts", "kit/lost.ts", "web/lost.ts")
	for file, reached := range map[string]bool{"examples/box/lost.ts": true, "kit/lost.ts": true, "web/lost.ts": false} {
		if reason, reported := reasons[file]; !reported || (reason != "") != reached {
			t.Errorf("%s: reason = %q", file, reason)
		}
	}
	if asked != 1 {
		t.Errorf("the packages are read %d times", asked)
	}
	for _, loader := range []string{
		"apps/playground/load.ts", "demos/chat/load.ts", "kit/__fixtures__/load.ts", "kit/test/load.ts", "e2e/load.ts",
		"benchmarks/load.ts", "apps/docs/load.ts", "packages/chat-example/load.ts", "Demo/load.ts",
	} {
		if reasons, _ := reachReasons(loader, "web/lost.ts"); reasons["web/lost.ts"] != "" {
			t.Errorf("a load in %s reaches the product: %q", loader, reasons["web/lost.ts"])
		}
	}
	if reasons, _ := reachReasons("examples/box/load.ts", "web/load.ts", "cli/lost.ts"); !strings.Contains(reasons["cli/lost.ts"], "web/load.ts:7") {
		t.Errorf("the load of the product is lost: %q", reasons["cli/lost.ts"])
	}
}
