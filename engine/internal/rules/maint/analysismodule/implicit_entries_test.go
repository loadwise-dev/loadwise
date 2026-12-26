package analysismodule

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func TestNetlifyFunctionConsumers(t *testing.T) {
	const entry = "netlify/functions/publish.ts"
	const handler = "exports.handler = async event => event.body"
	sources := map[string]string{
		entry:                              handler + "; exports.stale = 1",
		"netlify/functions/helper.ts":      "exports.helper = () => 1",
		"netlify/functions/shadowed.ts":    "const exports = {}; exports.handler = () => 1",
		"netlify/functions/types.ts":       "export type handler = string",
		"netlify/functions/nested/work.ts": handler,
		"src/netlify/functions/publish.ts": handler,
		"netlify/functions/unused.tsx":     handler,
	}
	var files projectFiles
	var usages []model.ModuleUsage
	for file, text := range sources {
		files.jsFiles = append(files.jsFiles, file)
		usages = append(usages, collectModuleUsage(createSourceFile("/project/"+file, text), file, model.ModuleResolver{}))
	}
	never := func(string) bool { return false }
	for _, config := range []string{"netlify.toml", "other/netlify.toml"} {
		files.inventory = append([]string{config}, files.jsFiles...)
		findings := rootunused.CheckUnusedModules(rootunused.UnusedModulesInput{
			Files: files.jsFiles, Usages: usages, IsEntryPoint: never, IsToolingFile: never,
			SiblingUsages: platformFunctionImports(files, usages),
		})
		if len(findings) != len(sources) {
			t.Fatalf("%s: got %d findings for %d files", config, len(findings), len(sources))
		}
		for _, finding := range findings {
			if config == "netlify.toml" && finding.File() == entry {
				if finding.RuleID() != "unused-export" || !strings.Contains(finding.String("message"), "stale") {
					t.Errorf("handler should be used and stale should remain: %v", finding)
				}
			} else if finding.RuleID() != "unreferenced-file" {
				t.Errorf("%s: unexpected finding %v", config, finding)
			}
		}
	}
}
