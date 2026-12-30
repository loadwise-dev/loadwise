package corejsonreact

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestHandedBackName(t *testing.T) {
	for _, test := range []struct{ expression, name string }{
		{"items", "items"},
		{"(tags as string[]).sort()", "tags"},
		{"(tags.reverse)()", "tags"},
		{"items!.fill(0)", "items"},
		{"بيانات.copyWithin(1, 0)", "بيانات"},
		{"items.toSorted()", ""},
		{"items.Sort()", ""},
		{"items.push(1)", ""},
		{"items['sort']()", "items"},
		{"items[method]()", ""},
		{"items['toSorted']()", ""},
		{"state.items.sort()", ""},
		{"items.slice().reverse()", ""},
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/state.ts", Path: "/state.ts"}, test.expression, core.ScriptKindTS)
		argument := sharedmisc.UnwrapExpression(source.Statements.Nodes[0].Expression())
		name := handedBackName(argument)
		if test.name == "" {
			if name != nil {
				t.Errorf("%s unexpectedly handed back %q", test.expression, name.Text())
			}
		} else if name == nil || name.Text() != test.name {
			t.Errorf("%s should hand back %q", test.expression, test.name)
		}
	}
}

func TestStateInPlaceLiteralMethods(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/react/package.json": `{"name":"react","types":"index.d.ts","version":"18.0.0"}`,
		"node_modules/react/index.d.ts":   `export function useState<T>(value: T): [T, (next: T) => void]`,
		"component.ts": `import { useState } from "react";
function Component(method: "sort" | "toSorted") {
  const [tags, setTags] = useState<string[]>([]);
  function sorted() { setTags(tags['sort']()) }
  function reversed() { setTags((tags["reverse"])()) }
  function dynamic() { setTags(tags[method]()) }
  function copy() { setTags(tags["slice"]().sort()) }
  function fresh() { setTags(tags["toSorted"]()) }
  function direct() { setTags(tags.sort()) }
}`,
	})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "component.ts"), "reliability")
	var findings []*rule.Finding
	checkStateMutations(context, "component.ts", &findings)
	var lines []int
	for _, finding := range findings {
		lines = append(lines, finding.Line())
	}
	if !slices.Equal(lines, []int{4, 5, 9}) {
		t.Errorf("mutation lines = %v, want [4 5 9]", lines)
	}
}

func TestStateMutationEvaluationOrder(t *testing.T) {
	const filename = "/component.ts"
	const source = `import { useState } from "react";
function Component(update: boolean) {
  const [item, setItem] = useState({ count: 0 });
  if (update) item.count = (setItem(item), 1);
  if (!update) setItem(item);
  setItem(item);
  try { return; } finally { setItem(item); }
  setItem(item);
}`
	context := reactTestContext(t, filename, source)
	var findings []*rule.Finding
	checkStateMutations(context, "component.ts", &findings)
	var lines []int
	for _, finding := range findings {
		lines = append(lines, finding.Line())
	}
	// The RHS runs before the write, the opposite guard excludes it, and only finally runs after return.
	if !slices.Equal(lines, []int{6, 7}) {
		t.Errorf("mutated state handed back on lines %v, want [6 7]", lines)
	}
}

func reactTestContext(t *testing.T, filename, source string) *rule.Context {
	t.Helper()
	return reactProjectContext(t, filename, map[string]string{filename: source})
}

func reactProjectContext(t *testing.T, filename string, project map[string]string) *rule.Context {
	t.Helper()
	files := vfstest.FromMap(project, true)
	options := &core.CompilerOptions{NoLib: core.TSTrue}
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config:         tsoptions.NewParsedCommandLine(options, []string{filename}, tspath.ComparePathsOptions{CurrentDirectory: "/"}),
		Host:           compiler.NewCompilerHost("/", files, "/", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	scan := &rule.Scan{CurrentDirectory: "/", FS: files}
	job := &rule.Program{Scan: scan, TS: program, Checker: typeChecker, Options: options, FS: files}
	t.Cleanup(job.Track())
	return rule.NewContext(scan, job, program.GetSourceFile(filename), "reliability")
}

func TestGuardedFactsRetainOrderAndIdentity(t *testing.T) {
	first, second, third := &ast.Symbol{Name: "tags"}, &ast.Symbol{Name: "tags"}, &ast.Symbol{Name: "items"}
	before := jskit.NewSet[any](first, second, third)
	held := excluding(before, jskit.NewSet[any](second))
	if !slices.Equal(held.Values(), []any{first, third}) {
		t.Fatal("guard removed a different binding or reordered facts")
	}
	addAll(held, jskit.NewSet[any](third, second))
	addAll(held, nil)
	if !slices.Equal(held.Values(), []any{first, third, second}) {
		t.Fatal("write order changed at join")
	}
	if !slices.Equal(before.Values(), []any{first, second, third}) {
		t.Fatal("a branch modified the incoming facts")
	}
}
