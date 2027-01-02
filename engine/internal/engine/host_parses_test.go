package engine

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/binder"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parseOptionsFor(fileName string, indicator ast.ExternalModuleIndicatorOptions) ast.SourceFileParseOptions {
	return ast.SourceFileParseOptions{FileName: fileName, Path: tspath.Path(fileName), ExternalModuleIndicatorOptions: indicator}
}

var (
	jsxIndicator   = ast.ExternalModuleIndicatorOptions{JSX: true}
	forceIndicator = ast.ExternalModuleIndicatorOptions{Force: true}
)

// Under -race this checks the scanner's flag read against the binder's
// reachability updates on the same function declaration.
func TestSharedTokenPositionDuringBinding(t *testing.T) {
	const prefix = "/* leading trivia */ "
	var parses sharedParses
	options := parseOptionsFor("/shared.ts", ast.ExternalModuleIndicatorOptions{})
	file := parses.get(options, prefix+"export default function () {}", core.ScriptKindTS)
	bound := make(chan struct{})
	go func() {
		binder.BindSourceFile(file)
		close(bound)
	}()
	start := tsx.Start(file, file.Statements.Nodes[0])
	<-bound
	if start != len(prefix) {
		t.Fatalf("function starts at %d, want %d", start, len(prefix))
	}
}

func TestSharedParsesShareModuleTreesAcrossIndicatorOptions(t *testing.T) {
	cases := []struct {
		name     string
		fileName string
		text     string
	}{
		{"module with an import", "/project/view.tsx", "import { h } from './h';\nexport const view = () => <div />;\n"},
		{"module through import.meta", "/project/meta.ts", "const url = import.meta.url;\n"},
		{"declaration without exports", "/project/globals.d.ts", "declare const version: string;\n"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			parses := &sharedParses{}
			scriptKind := core.GetScriptKindFromFileName(testCase.fileName)
			defaultTree := parses.get(parseOptionsFor(testCase.fileName, ast.ExternalModuleIndicatorOptions{}), testCase.text, scriptKind)
			for _, indicator := range []ast.ExternalModuleIndicatorOptions{jsxIndicator, forceIndicator} {
				shared := parses.get(parseOptionsFor(testCase.fileName, indicator), testCase.text, scriptKind)
				if shared != defaultTree {
					t.Fatalf("options %+v parsed the file again instead of sharing the default tree", indicator)
				}
				fresh := parser.ParseSourceFile(parseOptionsFor(testCase.fileName, indicator), testCase.text, scriptKind)
				if (fresh.ExternalModuleIndicator == nil) != (shared.ExternalModuleIndicator == nil) ||
					(fresh.ExternalModuleIndicator != nil && fresh.ExternalModuleIndicator.Kind != shared.ExternalModuleIndicator.Kind) {
					t.Fatalf("options %+v: shared indicator differs from a fresh parse", indicator)
				}
			}
			if parsed := parses.parsed.Load(); parsed != 1 {
				t.Fatalf("parsed %d times, want 1", parsed)
			}
		})
	}
}

func TestSharedParsesParseScriptsAgainWhenOptionsDecideTheIndicator(t *testing.T) {
	parses := &sharedParses{}
	fileName := "/project/script.tsx"
	text := "const view = <div />;\n"
	scriptKind := core.GetScriptKindFromFileName(fileName)
	defaultTree := parses.get(parseOptionsFor(fileName, ast.ExternalModuleIndicatorOptions{}), text, scriptKind)
	if defaultTree.ExternalModuleIndicator != nil {
		t.Fatal("a script without imports should not be a module under the default options")
	}
	jsxTree := parses.get(parseOptionsFor(fileName, jsxIndicator), text, scriptKind)
	if jsxTree == defaultTree || jsxTree.ExternalModuleIndicator == nil {
		t.Fatal("react-jsx options should make the JSX script a module in its own tree")
	}
	forcedTree := parses.get(parseOptionsFor(fileName, forceIndicator), text, scriptKind)
	if forcedTree == defaultTree || forcedTree.ExternalModuleIndicator != forcedTree.AsNode() {
		t.Fatal("forced module detection should make the script a module in its own tree")
	}
	if again := parses.get(parseOptionsFor(fileName, jsxIndicator), text, scriptKind); again != jsxTree {
		t.Fatal("the react-jsx tree should be parsed once")
	}
	if parsed := parses.parsed.Load(); parsed != 3 {
		t.Fatalf("parsed %d times, want 3", parsed)
	}
}

func TestSharedParsesReusePlainScriptsWithJSXDetection(t *testing.T) {
	for _, example := range []struct{ name, text string }{
		{"/project/plain.ts", "const values: Array<string> = [];"},
		{"/project/plain.tsx", "const title = 'Order summary';"},
		{"/project/plain.js", "console.log('hello');"},
	} {
		t.Run(example.name, func(t *testing.T) {
			var parses sharedParses
			kind := core.GetScriptKindFromFileName(example.name)
			jsxTree := parses.get(parseOptionsFor(example.name, jsxIndicator), example.text, kind)
			defaultTree := parses.get(parseOptionsFor(example.name, ast.ExternalModuleIndicatorOptions{}), example.text, kind)
			if jsxTree != defaultTree || jsxTree.ExternalModuleIndicator != nil || parses.parsed.Load() != 1 {
				t.Fatalf("plain script parsed %d times, want one non-module tree", parses.parsed.Load())
			}
			forced := ast.ExternalModuleIndicatorOptions{JSX: true, Force: true}
			forcedTree := parses.get(parseOptionsFor(example.name, forced), example.text, kind)
			if forcedTree == defaultTree || forcedTree.ExternalModuleIndicator != forcedTree.AsNode() {
				t.Fatal("forced module detection must still mark the script as a module")
			}
		})
	}
}

func TestSharedParsesUseRecoveredTSXForJSXDetection(t *testing.T) {
	var parses sharedParses
	const fileName = "/project/view.ts"
	const text = "const view = <div />;"
	tree := parses.get(parseOptionsFor(fileName, jsxIndicator), text, core.ScriptKindTS)
	if !scannedAsTSX(tree) || tree.ExternalModuleIndicator == nil {
		t.Fatal("the JSX script recovered from .ts should be a module under react-jsx")
	}
}

func BenchmarkSharedParses(benchmark *testing.B) {
	options := parseOptionsFor("/project/plain.tsx", jsxIndicator)
	text := strings.Repeat("console.log('hello');\n", 64)
	benchmark.Run("plain-script", func(benchmark *testing.B) {
		for benchmark.Loop() {
			var parses sharedParses
			parses.get(options, text, core.ScriptKindTSX)
		}
	})
	benchmark.Run("cached-module", func(benchmark *testing.B) {
		var parses sharedParses
		const module = "export const value = 1;"
		parses.get(options, module, core.ScriptKindTSX)
		for benchmark.Loop() {
			parses.get(options, module, core.ScriptKindTSX)
		}
	})
}

func TestScanParsesOnlyRecoverCleanJSXInTypeScript(t *testing.T) {
	for _, example := range []struct {
		name, file, text string
		wantKind         core.ScriptKind
		wantError        bool
	}{
		{"nested", "view.ts", "export const View = () => <Box width={4}><Label>Title</Label></Box>;", core.ScriptKindTSX, false},
		{"self closing", "image.ts", "export const image = <img />;", core.ScriptKindTSX, false},
		{"spaced closing", "image.ts", "export const image = <img / >;", core.ScriptKindTSX, false},
		{"newline closing", "image.ts", "export const image = <img /\n>;", core.ScriptKindTSX, false},
		{"broken comparison", "comparison.ts", "const smaller = left < right / ;", core.ScriptKindTS, true},
		{"fragment", "list.ts", "export const List = () => <>{items.map(render)}</>;", core.ScriptKindTSX, false},
		{"valid assertion", "cast.ts", "const value = <string>text; // </div>", core.ScriptKindTS, false},
		{"broken JSX", "bad.ts", "const view = <Box><Label /></Bad>;", core.ScriptKindTS, true},
		{"still invalid", "bad.ts", "const view = <Box />; const missing = ;", core.ScriptKindTS, true},
		{"declaration", "types.d.ts", "const view = <Box />;", core.ScriptKindTS, true},
		{"module", "view.mts", "const view = <Box />;", core.ScriptKindTS, true},
	} {
		t.Run(example.name, func(t *testing.T) {
			name := "/project/" + example.file
			options := parseOptionsFor(name, ast.ExternalModuleIndicatorOptions{})
			parses := &sharedParses{}
			kind := core.GetScriptKindFromFileName(name)
			shared := parses.get(options, example.text, kind)
			if parses.lookup(options, kind) != shared {
				t.Fatal("shared parse was not stored under its original key")
			}
			for _, file := range []*ast.SourceFile{shared, parseStandaloneSource(name, example.text)} {
				if file.ScriptKind != example.wantKind || (len(file.Diagnostics()) != 0) != example.wantError {
					t.Errorf("kind = %v, diagnostics = %d", file.ScriptKind, len(file.Diagnostics()))
				}
				if file.FileName() != name || file.Text() != example.text {
					t.Error("parse changed source path or offsets")
				}
				if example.wantError {
					original := parser.ParseSourceFile(options, example.text, kind).Diagnostics()
					if !slices.EqualFunc(file.Diagnostics(), original, ast.EqualDiagnostics) {
						t.Error("failed TSX retry changed the TypeScript diagnostics")
					}
				}
			}
		})
	}
}
