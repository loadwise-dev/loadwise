package queryloopsguard

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/functioncache"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormormloop"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Rebuild rule state and the fact index per batch, keeping the compiler warm.
// Compare the same declarations with replay off, first populated, and reused.
func BenchmarkServiceLeafReplay(benchmark *testing.B) {
	const functions = 40
	for _, width := range []int{12, 64} {
		var forwards, leaves strings.Builder
		var names []string
		var imports []string
		for index := range functions {
			names = append(names, fmt.Sprintf("load%d", index))
			imports = append(imports, fmt.Sprintf("fetch%d", index))
			fmt.Fprintf(&forwards, "export function fetch%d(row: Row) { const projected = {\n", index)
			fmt.Fprintf(&leaves, "export function load%d(row: Row) { return {\n", index)
			for field := range width {
				fmt.Fprintf(&forwards, "field%d: row.field%d ?? 0,\n", field, field)
				fmt.Fprintf(&leaves, "key%d: row.field%d * 100,\n", field, field)
			}
			fmt.Fprintf(&forwards, "}; return load%d(projected); }\n", index)
			leaves.WriteString("}; }\n")
		}
		project := testprogram.New(benchmark, map[string]string{
			"types.ts":   "type Row = Record<string,number>",
			"leaves.ts":  leaves.String(),
			"forward.ts": "import {" + strings.Join(names, ",") + "} from './leaves.js';\n" + forwards.String(),
			"caller.ts":  "import {" + strings.Join(imports, ",") + "} from './forward.js'; declare const row: Row;\n" + strings.Join(imports, "(row);\n") + "(row);",
		})
		caller := project.File(benchmark, "caller.ts")
		calls := tsx.Statements(caller.AsNode())[2:]
		run := func(index *functioncache.Index) {
			program := &rule.Program{TS: project.Program, Checker: project.Checker, FS: project.FS, Options: project.Engine.Options, Scan: project.Engine.Scan}
			program.Scan.Functions = index
			context := &model.PerformanceRuleContext{Context: rule.NewContext(program.Scan, program, caller, "performance")}
			for _, statement := range calls {
				call := statement.Expression()
				declaration := ormormloop.ProjectServiceFunction(call, project.Checker)
				if declaration == nil || !ast.IsFunctionDeclaration(declaration) {
					benchmark.Fatal("missing wrapper")
				}
				if found := reachedOperations(call, declaration, context); !found.complete || len(found.operations) != 0 {
					benchmark.Fatal("unexpected operation")
				}
			}
		}
		seed := functioncache.New(nil)
		run(seed)
		previous := seed.Encode()
		if len(previous) == 0 {
			benchmark.Fatal("no syntax facts")
		}
		for _, mode := range []string{"off", "cold", "warm"} {
			benchmark.Run(fmt.Sprintf("fields=%d/%s", width, mode), func(bench *testing.B) {
				bench.ReportAllocs()
				for bench.Loop() {
					var index *functioncache.Index
					switch mode {
					case "warm":
						index = functioncache.New(previous)
					case "cold":
						index = functioncache.New(nil)
					}
					run(index)
					if index != nil {
						index.Encode()
					}
				}
			})
		}
	}
}
