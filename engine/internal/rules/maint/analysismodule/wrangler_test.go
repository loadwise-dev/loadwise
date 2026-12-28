package analysismodule

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestWranglerModuleExports(t *testing.T) {
	const config = "packages/chat/wrangler.jsonc"
	const worker = "packages/chat/src/task.ts"
	const other = "src/task.ts"
	const source = `export default {fetch() {}}
export class Room {}
export class Elsewhere {}
export const obsolete = 42`
	const header = `{"name":"chat","compatibility_date":"2026-01-02",`
	const valid = header + `
  // Entry resolved from the worker's config directory.
  "main":"./src/task.ts",
  "durable_objects":{"bindings":[
    {"name":"ROOM","class_name":"Room"},
    {"name":"REMOTE","class_name":"Elsewhere","script_name":"other"},
    {"class_name":"obsolete"}
  ]},}`
	for _, sample := range []struct {
		label, body string
		isWorker    bool
	}{
		{"worker", valid, true},
		{"bare main", `{"main":"src/task.ts"}`, false},
		{"invalid date", `{"name":"chat","compatibility_date":"later","main":"src/task.ts"}`, false},
		{"outside", header + `"main":"../../src/task.ts"}`, false},
		{"missing file", header + `"main":"./missing/task.ts"}`, false},
		{"array", header + `"main":["./src/task.ts"]}`, false},
		{"malformed", header + `"main":"src/task.ts"`, false},
		{"comment", header + `/*"main":"src/task.ts",*/"other":"src/task.ts"}`, false},
	} {
		t.Run(sample.label, func(t *testing.T) {
			fileSystem := vfstest.FromMap(map[string]string{"/project/" + config: sample.body}, true)
			files := []string{worker, other}
			scripts := operatorReferences(fileSystem, "/project", []string{config}, jskit.NewSet(files...), 1)
			usage := collectModuleUsage(createSourceFile("/project/"+worker, source), worker, model.ModuleResolver{})
			never := func(string) bool { return false }
			findings := rootunused.CheckUnusedModules(rootunused.UnusedModulesInput{
				Files: files, Usages: []model.ModuleUsage{usage, {}}, IsEntryPoint: never, IsToolingFile: never, OperatorScripts: &scripts,
			})
			var names []string
			for _, finding := range findings {
				names = append(names, finding.File()+":"+finding.String("exportName"))
			}
			want := []string{worker + ":", other + ":"}
			if sample.isWorker {
				want = []string{worker + ":Elsewhere", worker + ":obsolete", other + ":"}
			}
			if !slices.Equal(names, want) {
				t.Fatalf("got %v, want %v", names, want)
			}
		})
	}
}
