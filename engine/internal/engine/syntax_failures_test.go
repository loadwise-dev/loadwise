package engine

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// Cases of test/shared/valid-javascript.test.ts.

const octalScript = "const banner = '\\033[1;92mpnpm\\033[0;31m';\nconsole.error(banner, 0777, 08);\n"

func parsedScript(name string, text string) *ast.SourceFile {
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: tspath.Path(name)}, text, core.GetScriptKindFromFileName(name))
}

// Both the engine's skipped files and the analyzers' own reads filter the same diagnostics.
func remainingCodes(fileSystem vfs.FS, name string, text string) (engineCodes []int32, analyzerCodes []int32) {
	source := parsedScript(name, text)
	codes := func(diagnostics []*ast.Diagnostic) []int32 {
		found := []int32{}
		for _, diagnostic := range diagnostics {
			found = append(found, diagnostic.Code())
		}
		return found
	}
	return codes(remainingSyntaxFailures(fileSystem, source, source.Diagnostics())),
		codes(coresyntaxast.RemainingSyntaxFailures(fileSystem, name, source.Diagnostics(), coresyntaxast.LocateDiagnostic, &text))
}

func TestLegacyOctalFormsAreValidOnlyInSloppyScripts(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{
		"/project/package.json":     "{}",
		"/project/esm/package.json": `{ "type": "module" }`,
	}, true)
	strictFunction := "function run() {\n  'use strict';\n  return '\\033';\n}\nconst loose = '\\033';\n"
	for _, test := range []struct {
		name, text string
		count      int
		only       int32
	}{
		{"/project/script.js", octalScript, 0, 0},
		{"/project/script.cjs", octalScript, 0, 0},
		{"/project/module.mjs", octalScript, 4, 0},
		{"/project/module.js", octalScript + "export {};\n", 4, 0},
		{"/project/strict.js", "'use strict';\n" + octalScript, 4, 0},
		{"/project/types.ts", octalScript, 4, 0},
		{"/project/function.js", strictFunction, 1, 1487},
		{"/project/class.js", "class Banner {\n  text = '\\033';\n}\n", 1, 1487},
		{"/project/template.js", "const banner = `\\033`;\n", 1, 1487},
		{"/project/esm/script.js", octalScript, 4, 0},
		{"/project/esm/script.cjs", octalScript, 0, 0},
	} {
		engineCodes, analyzerCodes := remainingCodes(fileSystem, test.name, test.text)
		for _, codes := range [][]int32{engineCodes, analyzerCodes} {
			if len(codes) != test.count || test.only != 0 && !slices.Equal(codes, []int32{test.only}) {
				t.Errorf("%s: %v", test.name, codes)
			}
		}
	}
}

func TestReservedNameAndDelimiterHints(t *testing.T) {
	reasons := func(text string) []string {
		source := parsedScript("/project/sample.js", text)
		found := []string{}
		for _, diagnostic := range source.Diagnostics() {
			message := syntaxFailureMessage(source, diagnostic)
			if analyzerMessage := coresyntaxast.SyntaxFailureMessage(source, diagnostic, nil); analyzerMessage != message {
				t.Errorf("%q: %q and %q", text, message, analyzerMessage)
			}
			found = append(found, message)
		}
		return found
	}
	if got := reasons("request.then(({ return }) => {});"); len(got) == 0 || !strings.Contains(got[0], "TS1005") || !strings.Contains(got[0], "reserved property name") {
		t.Errorf("reserved binding: %q", got)
	}
	if got := reasons("request.then(({ return: result }) => use(result));"); len(got) != 0 {
		t.Errorf("aliased binding: %q", got)
	}
	for _, text := range []string{"const { value: } = input;", "const invalid = call());"} {
		if got := reasons(text); len(got) == 0 || strings.Contains(got[0], "reserved property name") {
			t.Errorf("%q: %q", text, got)
		}
	}
	later := reasons("const broken = ; const { return } = input; const { return: } = input;")
	if len(later) != 3 || !strings.Contains(later[1], "reserved property name") || strings.Contains(later[2], "reserved property name") {
		t.Errorf("later bindings: %q", later)
	}
	if got := reasons("function run() {"); len(got) != 1 || !strings.Contains(got[0], "TS1005") || !strings.Contains(got[0], "opening delimiter at 1:16") {
		t.Errorf("delimiter: %q", got)
	}
}
