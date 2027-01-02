package requestnode

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestGraphLocalCallerBudget(t *testing.T) {
	const direct = "run([1]);"
	const other = "unrelated.run();"
	noise := strings.Repeat(other, maxCallSites)
	cases := []struct {
		name, sites string
		want        int
		complete    bool
	}{
		{"before", noise + direct, 1, false},
		{"after", direct + noise, 1, false},
		{"unrelated", noise + other, 0, false},
		{"exact", strings.Repeat(direct, maxCallSites), maxCallSites, true},
		{"full", strings.Repeat(direct, maxCallSites+1), maxCallSites, false},
		{"partial", other + strings.Repeat(direct, maxCallSites+1), maxCallSites, false},
		{"boundary", strings.Repeat(other, maxLocalCandidates-1) + direct, 1, false},
		{"beyond", strings.Repeat(other, maxLocalCandidates) + direct, 0, false},
		{"unknown", "unknownTarget.run();" + direct, 1, false},
	}
	files := map[string]string{}
	for _, sample := range cases {
		source := "export function run(input: number[]) {} const unrelated = { run() {} }; " + sample.sites
		files[sample.name+".ts"] = strings.ReplaceAll(source, "run", "run_"+sample.name)
	}
	project := testprogram.New(t, files)
	for _, sample := range cases {
		file := project.File(t, sample.name+".ts")
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
		target := file.Statements.Nodes[0]
		local := hotPathStateOf(context).findCallers(context, target, false)
		if len(local.calls) != sample.want || local.complete != sample.complete {
			t.Errorf("%s: local calls=%d complete=%t, want %d, %t", sample.name, len(local.calls), local.complete, sample.want, sample.complete)
		}
		for _, call := range CallersOf(context, target) {
			if len(call.Arguments()) != 1 {
				t.Errorf("%s: included unrelated call %s", sample.name, context.NodeText(call))
			}
		}
		all, complete := AllProjectCallers(context, target)
		if complete != sample.complete || (!complete && all != nil) || (complete && len(all) != sample.want) {
			t.Errorf("%s: project calls=%d complete=%t", sample.name, len(all), complete)
		}
	}
}

func TestGraphLaterCallersRequireExactDeclaration(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"transform.ts": `
   export function convert(value: number) {}
   export class Transform { convert(value: number) {} }
  `,
		"caller.ts": `
   import { Transform } from "./transform";
   declare function require(name: string): any;
   const { convert } = require("./transform");
   const unrelated = { convert() {} };
  ` + strings.Repeat("unrelated.convert();", maxCallSites) + `
   convert(1);
   new Transform().convert(2);
   function invoke() {
    const convert = (value: number) => {};
    convert(3);
   }
  `,
	})
	file := project.File(t, "transform.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	for _, node := range tsx.Preorder(file) {
		if !ast.IsMethodDeclaration(node) {
			continue
		}
		calls := CallersOf(context, node)
		if len(calls) != 1 || len(calls[0].Arguments()) != 1 || calls[0].Arguments()[0].Text() != "2" {
			t.Fatalf("expected only the Transform method call, got %d callers", len(calls))
		}
		return
	}
	t.Fatal("missing method declaration")
}
