package architecture

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestCliHelperReachabilityThroughBaseURL(test *testing.T) {
	const helper = "src/helper.ts"
	source := parseCase(helper, "export function run() {}")
	for _, scenario := range []struct {
		name      string
		options   string
		specifier string
		cliOnly   bool
	}{
		{"unresolved import", `{}`, "helper", true},
		{"baseUrl only", `{"baseUrl":"src"}`, "helper", false},
		{"paths relative to baseUrl", `{"baseUrl":"src","paths":{"@app/*":["*"]}}`, "@app/helper", false},
		{"paths relative to config", `{"paths":{"@app/*":["./src/*"]}}`, "@app/helper", false},
	} {
		test.Run(scenario.name, func(test *testing.T) {
			files := vfstest.FromMap(map[string]string{
				"/proj/tsconfig.json":  `{"compilerOptions":` + scenario.options + `}`,
				"/proj/" + helper:      source.Text(),
				"/proj/scripts/job.ts": "import { run } from '../src/helper'; run()",
				"/proj/server.ts":      "import { run } from '" + scenario.specifier + "'; run()",
			}, true)
			if result := IsCliOnlyReachableHelper(files, source, helper, nil); result != scenario.cliOnly {
				test.Fatalf("CLI-only reachability = %v, want %v", result, scenario.cliOnly)
			}
		})
	}
}
