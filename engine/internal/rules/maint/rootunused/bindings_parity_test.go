package rootunused

import (
	"os"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// expectedBindingFindings were produced by dist/bin/loadwise.js maint --json --all-findings on the sources in testdata.
type bindingFinding struct {
	file    string
	line    int
	column  int
	ruleID  string
	message string
}

var expectedBindingFindings = []bindingFinding{
	{"src/scopes.tsx", 1, 17, "unused-import", "'Fragment' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 1, 27, "unused-import", "'useState' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 2, 10, "unused-import", "'A' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 2, 13, "unused-import", "'B' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 2, 19, "unused-import", "'D' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 2, 22, "unused-import", "'E' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 2, 28, "unused-import", "'G' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 2, 31, "unused-import", "'H' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 2, 34, "unused-import", "'I' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 2, 37, "unused-import", "'J' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 2, 43, "unused-import", "'L' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 3, 15, "unused-import", "'M' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 4, 8, "unused-import", "'def' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 6, 10, "unused-import", "'Tpl' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 6, 15, "unused-import", "'Cond' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/scopes.tsx", 21, 7, "unused-local-variable", "'fnExpr' is declared but never read. Delete it, or prefix it with an underscore if the value is kept on purpose. If the initializer has side effects, keep the expression and drop only the name."},
	{"src/scopes.tsx", 22, 7, "unused-local-variable", "'tag' is declared but never read. Delete it, or prefix it with an underscore if the value is kept on purpose. If the initializer has side effects, keep the expression and drop only the name."},
	{"src/scopes.tsx", 23, 10, "unused-local-function", "'Unused2' is a local function with no references. Remove the declaration if it is not needed."},
	{"src/js.js", 5, 7, "unused-local-variable", "'dead' is declared but never read. Delete it, or prefix it with an underscore if the value is kept on purpose. If the initializer has side effects, keep the expression and drop only the name."},
	{"src/main.ts", 2, 8, "unused-import", "'fs' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/main.ts", 2, 14, "unused-import", "'readFile' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/main.ts", 2, 24, "unused-import", "'wf' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/main.ts", 3, 8, "unused-import", "'ns' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/main.ts", 4, 15, "unused-import", "'Foo' is imported but never used. Remove it so readers and bundlers do not have to wonder why it is there."},
	{"src/main.ts", 8, 7, "unused-local-variable", "'unusedLocal' is declared but never read. Delete it, or prefix it with an underscore if the value is kept on purpose. If the initializer has side effects, keep the expression and drop only the name."},
	{"src/main.ts", 11, 7, "unused-local-variable", "'é' is declared but never read. Delete it, or prefix it with an underscore if the value is kept on purpose. If the initializer has side effects, keep the expression and drop only the name."},
	{"src/main.ts", 13, 10, "unused-local-function", "'unusedFn' is a local function with no references. Remove the declaration if it is not needed."},
	{"src/main.ts", 17, 9, "unused-local-variable", "'inner' is declared but never read. Delete it, or prefix it with an underscore if the value is kept on purpose. If the initializer has side effects, keep the expression and drop only the name."},
	{"src/main.ts", 18, 12, "unused-local-function", "'innerFn' is a local function with no references. Remove the declaration if it is not needed."},
	{"src/main.ts", 22, 21, "unused-local-variable", "'deadEmoji' is declared but never read. Delete it, or prefix it with an underscore if the value is kept on purpose. If the initializer has side effects, keep the expression and drop only the name."},
	{"src/main.ts", 23, 7, "unused-local-variable", "'onlyEmoji' is declared but never read. Delete it, or prefix it with an underscore if the value is kept on purpose. If the initializer has side effects, keep the expression and drop only the name."},
	{"src/main.ts", 23, 33, "unused-local-variable", "'deadAfter' is declared but never read. Delete it, or prefix it with an underscore if the value is kept on purpose. If the initializer has side effects, keep the expression and drop only the name."},
}

func parseTestdata(test testing.TB, name string, kind core.ScriptKind) *ast.SourceFile {
	test.Helper()
	text, err := os.ReadFile("testdata/" + name)
	if err != nil {
		test.Fatal(err)
	}
	fileName := "/project/src/" + name
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: tspath.Path(fileName)}, string(text), kind)
}

func TestStaticBlockUsesAndShadowsImports(test *testing.T) {
	const file = "/project/src/app.module.ts"
	const text = `import { registerSchemas, controllers, local } from './registry';
export class ApiModule {
	static {
		registerSchemas({ controllers });
		if (controllers.length) { var local = controllers[0]; }
		registerSchemas(local);
	}
}`
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: file, Path: file}, text, core.ScriptKindTS)
	unused := UnusedImportBindings(source, nil)
	if len(unused) != 1 || unused[0].Name != "local" {
		test.Fatalf("unused imports = %v, want only the binding shadowed by the static block's var", unused)
	}
}

func TestUnusedBindingsIgnoreMemberNames(test *testing.T) {
	const file = "src/members.ts"
	const fileName = "/project/" + file
	const source = `import { fromProperty, used } from './inputs';
const local = 1;
function callback() {}
const obj = { fromProperty: 2, local: 3, callback() {}, used };
export const result = obj.fromProperty + obj.local + obj.callback() + late();
import './setup';
import { late } from './helpers';`
	parse := func(text string) *ast.SourceFile {
		return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: fileName}, text, core.ScriptKindTS)
	}
	got := CheckUnusedBindings(parse(source), file, nil)
	want := []string{"unused-import", "unused-local-variable", "unused-local-function"}
	if len(got) != len(want) {
		test.Fatalf("got %d findings, want %d", len(got), len(want))
	}
	for index, finding := range got {
		if finding.RuleID() != want[index] || finding.Line() != index+1 {
			test.Errorf("got %s on line %d, want %s on line %d", finding.RuleID(), finding.Line(), want[index], index+1)
		}
	}
	view := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/view.tsx", Path: "/view.tsx"}, "export const view = <Comp eval={x} />;", core.ScriptKindTSX)
	if gatherFacts(maintanalysis.ReadSource(view)).hasDynamicScope {
		test.Fatal("a JSX attribute named eval cannot read locals")
	}
	for _, expression := range []string{"obj.eval();", "consume({eval: used});", "interface Options { eval: boolean }", "(0, eval)('local');", "eval?.('local');"} {
		if findings := CheckUnusedBindings(parse(source+"\n"+expression), file, nil); len(findings) != len(want) {
			test.Errorf("%s produced %d findings, want %d", expression, len(findings), len(want))
		}
	}
	for _, expression := range []string{"eval('local');", "(eval)('local');", "(eval as Function)('local');", "with (obj) { callback(); }"} {
		if findings := CheckUnusedBindings(parse(source+"\n"+expression), file, nil); len(findings) != 0 {
			test.Errorf("dynamic scope %s produced %d findings", expression, len(findings))
		}
	}
}

func TestUnusedBindingsDistinguishIntrinsicTagsFromReads(test *testing.T) {
	const file = "/project/src/view.tsx"
	const declarations = `import { section } from "./kit";
const header = 1;
function footer() {}
import { Card, ui } from "./kit";
export const view = `
	for _, sample := range []struct {
		view string
		want []string
	}{
		{`<section><header/><Card/><ui.Button/><footer/></section>`, []string{"unused-import", "unused-local-variable", "unused-local-function"}},
		{`<section><Card {...{section, header, footer}}/><ui.Button/></section>`, nil},
		{`<section><Card onClick={footer}/><ui.Button/>{section}{header}</section>`, nil},
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: file, Path: file}, declarations+sample.view, core.ScriptKindTSX)
		findings := CheckUnusedBindings(source, "src/view.tsx", &core.CompilerOptions{Jsx: core.JsxEmitReactJSX})
		if len(findings) != len(sample.want) {
			test.Errorf("%s: got %d findings, want %d", sample.view, len(findings), len(sample.want))
			continue
		}
		for index, finding := range findings {
			if finding.RuleID() != sample.want[index] || finding.Line() != index+1 {
				test.Errorf("%s: got %s on line %d, want %s on line %d", sample.view, finding.RuleID(), finding.Line(), sample.want[index], index+1)
			}
		}
	}
}

func TestUnusedLocalVariablesKeepJSXFactories(test *testing.T) {
	const file = "/project/src/view.tsx"
	for _, sample := range []*struct {
		name    string
		text    string
		options core.CompilerOptions
	}{
		{"classic", `const React = createReact();
const unused = 1;
export const view = <div />;`, core.CompilerOptions{Jsx: core.JsxEmitReact}},
		{"custom fragment", `const h = factory, Fragment = fragment;
const unused = 1;
export const view = <><div /></>;`, core.CompilerOptions{JsxFactory: "h", JsxFragmentFactory: "Fragment"}},
		{"without fragment", `const h = factory;
const Fragment = fragment;
export const view = <div />;`, core.CompilerOptions{JsxFactory: "h", JsxFragmentFactory: "Fragment"}},
		{"automatic", `export const view = <div />;
const React = createReact();`, core.CompilerOptions{Jsx: core.JsxEmitReactJSX}},
	} {
		test.Run(sample.name, func(test *testing.T) {
			source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: file, Path: file}, sample.text, core.ScriptKindTSX)
			findings := CheckUnusedBindings(source, "src/view.tsx", &sample.options)
			if len(findings) != 1 || findings[0].RuleID() != "unused-local-variable" || findings[0].Line() != 2 {
				test.Fatalf("got %d findings, want only the unused variable on line 2", len(findings))
			}
		})
	}
}

func TestUnusedLocalVariablesKeepScriptGlobals(test *testing.T) {
	const file = "/project/src/globals.ts"
	const text = `if (enabled) { var shared = 1; }
if (enabled) { let blockLocal = 2; }
function run() { if (enabled) { var functionLocal = 3; } }
class Counter { static { var classLocal = 4; } }
namespace Model { var namespaceLocal = 5; }`
	for _, module := range []bool{false, true} {
		code, expected := text, []int{2, 3, 4, 5}
		if module {
			code += "\nexport {};"
			expected = []int{1, 2, 3, 4, 5}
		}
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: file, Path: file}, code, core.ScriptKindTS)
		var reported []int
		for _, finding := range CheckUnusedBindings(source, "src/globals.ts", nil) {
			if finding.RuleID() == "unused-local-variable" {
				reported = append(reported, finding.Line())
			}
		}
		if !slices.Equal(reported, expected) {
			test.Fatalf("module=%v: got unused variables on lines %v, want %v", module, reported, expected)
		}
	}
}

func BenchmarkCheckUnusedBindings(benchmark *testing.B) {
	for _, sample := range []struct {
		file string
		kind core.ScriptKind
	}{
		{"main.ts", core.ScriptKindTS},
		{"scopes.tsx", core.ScriptKindTSX},
	} {
		benchmark.Run(sample.file, func(benchmark *testing.B) {
			source := parseTestdata(benchmark, sample.file, sample.kind)
			file := "src/" + sample.file
			benchmark.ReportAllocs()
			for benchmark.Loop() {
				CheckUnusedBindings(source, file, nil)
			}
		})
	}
}

func TestCheckUnusedBindingsMatchesTheTypeScript(t *testing.T) {
	sources := map[string]core.ScriptKind{"main.ts": core.ScriptKindTS, "js.js": core.ScriptKindJS, "scopes.tsx": core.ScriptKindTSX}
	for name, kind := range sources {
		sourceFile := parseTestdata(t, name, kind)
		file := "src/" + name
		got := []bindingFinding{}
		for _, finding := range CheckUnusedBindings(sourceFile, file, nil) {
			got = append(got, bindingFinding{finding.File(), finding.Line(), finding.Column(), finding.RuleID(), finding.String("message")})
		}
		want := []bindingFinding{}
		for _, expected := range expectedBindingFindings {
			if expected.file == file {
				want = append(want, expected)
			}
		}
		// The TypeScript report sorts by position; the function returns imports, then variables, then functions.
		if len(got) != len(want) {
			t.Fatalf("%s: %d findings, want %d: %v", name, len(got), len(want), got)
		}
		for _, expected := range want {
			if !slices.Contains(got, expected) {
				t.Errorf("%s: missing %v in %v", name, expected, got)
			}
		}
	}
}
