package architecturequalitydata

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

var (
	watchedModuleLiteral = jsre.MustCompile("['\"`](?:node:)?(?:fs|dns|crypto|zlib)['\"`]", "")
	deprecatedModuleRe   = jsre.MustCompile("['\"`](?:node:)?(?:punycode|domain)['\"`]", "")
)

func TestNodeCallbackPrefilterMatchesExpression(test *testing.T) {
	for _, text := range []string{
		"", "import fs from 'node:fs'", "require(\"dns\")", "const name = `node:zlib`",
		"/* 'crypto' */", "require(\n\t'fs'\n)", "'fs/promises'", "'node:DNS'", "' fs '",
		"const π = 'node:crypto'", "日本語", "/* 'dns\" */", "'zlib\u00A0'",
	} {
		if maintanalysis.TextMarksOf(text).Has(maintanalysis.MarkCallbackModule) != watchedModuleLiteral.Test(text) {
			test.Errorf("module hint differs for %q", text)
		}
	}
}

// The expected files hold what the TypeScript functions return for the sources in testdata (generated with the built
// lib/ of the same revision); each Go result must serialize to the same compact JSON, key order included.

func readTestdata(t *testing.T, name string) []byte {
	t.Helper()
	content, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return content
}

func parseSource(t *testing.T, name string, fileName string) *ast.SourceFile {
	t.Helper()
	kind := core.ScriptKindTS
	if strings.HasSuffix(fileName, ".js") {
		kind = core.ScriptKindJS
	}
	return parser.ParseSourceFile(
		ast.SourceFileParseOptions{FileName: fileName, Path: tspath.Path(fileName)},
		string(readTestdata(t, name+".txt")),
		kind,
	)
}

func expectedFindings(t *testing.T, file string) map[string][]json.RawMessage {
	t.Helper()
	expected := map[string][]json.RawMessage{}
	if err := json.Unmarshal(readTestdata(t, file), &expected); err != nil {
		t.Fatal(err)
	}
	return expected
}

func compact(t *testing.T, raw []byte) string {
	t.Helper()
	var buffer bytes.Buffer
	if err := json.Compact(&buffer, raw); err != nil {
		t.Fatal(err)
	}
	return buffer.String()
}

func assertFindings(t *testing.T, label string, expected []json.RawMessage, actual []*rule.Finding) {
	t.Helper()
	if len(expected) != len(actual) {
		t.Errorf("%s: expected %d findings, got %d", label, len(expected), len(actual))
	}
	for index := 0; index < min(len(expected), len(actual)); index++ {
		var encoded bytes.Buffer
		encoder := json.NewEncoder(&encoded)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(actual[index]); err != nil {
			t.Fatal(err)
		}
		if got, want := strings.TrimSpace(encoded.String()), compact(t, expected[index]); want != got {
			t.Errorf("%s[%d]:\nwant %s\n got %s", label, index, want, got)
		}
	}
}

func TestAnalyzeFunctions(t *testing.T) {
	expected := expectedFindings(t, "expected.json")
	maxDepth, maxComplexity := 2, 3
	limitsByIndex := []*FunctionLimits{nil, {MaxDepth: &maxDepth, MaxComplexity: &maxComplexity}}
	for _, name := range []string{"functionsDeep", "functionsQuery", "functionsComplex"} {
		source := parseSource(t, name, "/p/src/a.ts")
		for index, limits := range limitsByIndex {
			label := name + "#" + string(rune('0'+index))
			assertFindings(t, label, expected[label], AnalyzeFunctions(source, "src/a.ts", limits))
		}
	}
}

func TestCheckDeprecatedApis(t *testing.T) {
	expected := expectedFindings(t, "expected.json")
	for _, name := range []string{"deprecated", "deprecatedShadowed"} {
		assertFindings(t, name, expected[name], CheckDeprecatedApis(parseSource(t, name, "/p/src/a.ts"), "src/a.ts"))
	}
}

func TestDeprecatedModulePrefilterMatchesOriginal(test *testing.T) {
	for _, text := range []string{
		"", "import 'node:domain'", "require(\"punycode\")", "/* `node:punycode` */",
		"const π = 'domain'", "const domain = 'domains'", "'DOMAIN'", "import 'domain/sub'",
		"Buffer.from([])", "fs.rmdirSync(path)", "/* not deprecated */",
	} {
		want := deprecatedModuleRe.Test(text) || strings.Contains(text, bufferName)
		for _, deprecated := range deprecatedMembers {
			want = want || strings.Contains(text, deprecated.member)
		}
		if maintanalysis.TextMarksOf(text).Has(watchedNameMarks) != want {
			test.Errorf("deprecated API hint differs for %q", text)
		}
	}
}

func TestModernSyntaxPrefilterMatchesFullWalk(test *testing.T) {
	const filename = "/p/src/example.ts"
	for _, text := range []string{
		"", "export const value = 42", "export const π = '你好'", "/* then var arguments */",
		"export async function load() { return await get().then(use) }",
		"export function wrap() { return new Promise(resolve => get().then(resolve)); }",
		"export function wrap() { return arguments[0]; }", "export var count = 1;",
		"export function wrap() { return argum\\u0065nts[0]; }",
		"async function load() { return await get().th\\u0065n(use); }",
		"import {readFile} from 'node:fs'; readFile(path, () => {});",
		"const broken = ;", "function run() { for (let i = 0; i < 3; i++) {} }",
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: filename, Path: filename}, text, core.ScriptKindTS)
		for _, file := range []string{"src/example.ts", "src/example.test.ts"} {
			want := checkModernSyntaxCandidates(nil, nil, maintanalysis.ReadSource(source), file, nil)
			if got := CheckModernSyntaxWith(nil, nil, source, file, nil); !reflect.DeepEqual(got, want) {
				test.Errorf("%s differs for %q", file, text)
			}
		}
	}
}

// checkModernSyntax checks a standalone file without probing project metadata.
func checkModernSyntax(source *ast.SourceFile, file string, resolve model.SpecifierResolver) []*rule.Finding {
	return CheckModernSyntaxWith(nil, IsolatedChecker(nil, source), source, file, resolve)
}

func TestCheckModernSyntax(t *testing.T) {
	expected := expectedFindings(t, "expected.json")
	assertFindings(t, "modern", expected["modern"], checkModernSyntax(parseSource(t, "modern", "/p/src/a.ts"), "src/a.ts", nil))
	assertFindings(t, "modernScript", expected["modernScript"],
		checkModernSyntax(parseSource(t, "modernScript", "/p/src/a.js"), "src/a.js", nil))
	assertFindings(t, "modernTest", expected["modernTest"],
		checkModernSyntax(parseSource(t, "modern", "/p/src/a.test.ts"), "src/a.test.ts", nil))
}

func TestCheckDataAccessWrappedLoads(test *testing.T) {
	const file = "/p/src/service.ts"
	const text = `(require)('pg');
require(('pg/lib/client' as const));
import('pg' satisfies string);
(module!).require(('pg'));
module['require']('pg');
(module!)?.['require' as const]('pg/lib/client');
module[method]('pg');
module['require']('pg-extra');
other['require']('pg');
function shadowed(require, module) {
  (require)('pg');
  (module).require('pg');
  module['require']('pg');
}
require(prefix + 'pg');
import(loadName as string);
import type { Client } from 'pg';
require('pg-extra');`
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: file, Path: file}, text, core.ScriptKindTS)
	policy := &model.DataAccessPolicy{Modules: jskit.NewSet("pg")}
	var reported []int
	for _, finding := range CheckDataAccess(source, "src/service.ts", nil, policy, nil) {
		reported = append(reported, finding.Line())
	}
	if expected := []int{1, 2, 3, 4, 5, 6}; !slices.Equal(reported, expected) {
		test.Fatalf("reported loads on lines %v, want %v", reported, expected)
	}
}

func TestCheckDataAccess(t *testing.T) {
	expected := expectedFindings(t, "expected-data-access.json")
	source := parseSource(t, "dataAccess", "/p/src/service/a.ts")
	resolve := func(specifier string, _ string, _ *ast.Node, _ func(model.UnscannedLocation)) (string, bool) {
		if strings.HasPrefix(specifier, "./") {
			return "src/service/" + specifier[2:], true
		}
		return "", false
	}
	policy := func(execution model.TypescriptExecution) *model.DataAccessPolicy {
		return &model.DataAccessPolicy{
			Modules:             jskit.NewSet("pg", "mysql2", "mongodb"),
			LocalPaths:          []string{"src/db"},
			AllowedPaths:        []string{"src/data"},
			TypescriptExecution: execution,
		}
	}
	assertFindings(t, "emit", expected["emit"], CheckDataAccess(source, "src/service/a.ts", resolve, policy(model.TypescriptExecutionEmit), nil))
	assertFindings(t, "node", expected["node"], CheckDataAccess(source, "src/service/a.ts", resolve, policy(model.TypescriptExecutionNode), nil))
	assertFindings(t, "verbatim", expected["verbatim"],
		CheckDataAccess(source, "src/service/a.ts", resolve, policy(model.TypescriptExecutionEmit), &core.CompilerOptions{VerbatimModuleSyntax: core.TSTrue}))
	assertFindings(t, "allowed", expected["allowed"], CheckDataAccess(source, "src/data/x.ts", resolve, policy(model.TypescriptExecutionEmit), nil))
	relative := func(specifier string, _ string, _ *ast.Node, _ func(model.UnscannedLocation)) (string, bool) {
		if strings.HasPrefix(specifier, "../") {
			return "src/db/other", true
		}
		return "", false
	}
	assertFindings(t, "localRel", expected["localRel"], CheckDataAccess(source, "src/service/a.ts", relative, policy(model.TypescriptExecutionEmit), nil))
}

type snapshotExpectation struct {
	Files []string `json:"files"`
	Cases []struct {
		RuleId  string `json:"ruleId"`
		File    string `json:"file"`
		Related []struct {
			File string `json:"file"`
		} `json:"related"`
	} `json:"cases"`
	Archived          []string  `json:"archived"`
	Contexts          []*string `json:"contexts"`
	ContextsNoBundles []*string `json:"contextsNoBundles"`
}

func TestSnapshotContext(t *testing.T) {
	var expected snapshotExpectation
	if err := json.Unmarshal(readTestdata(t, "expected-snapshot.json"), &expected); err != nil {
		t.Fatal(err)
	}
	if archived := ArchivedCopies(expected.Files).Values(); !slices.Equal(archived, expected.Archived) {
		t.Errorf("ArchivedCopies: want %v, got %v", expected.Archived, archived)
	}
	snapshots := jskit.NewSet("snap/a.ts", "snap/b.ts")
	generated := jskit.NewSet("gen/a.ts")
	bundles := jskit.NewSet("bundle/a.ts", "bundle/b.ts")
	for index, testCase := range expected.Cases {
		finding := rule.NewFinding(testCase.File, 1, 1, testCase.RuleId, "message")
		if testCase.Related != nil {
			related := []any{}
			for _, site := range testCase.Related {
				related = append(related, rule.NewObject().Set("file", site.File))
			}
			finding.Set("related", related)
		}
		for _, variant := range []struct {
			bundles *jskit.Set[string]
			want    *string
		}{{bundles, expected.Contexts[index]}, {nil, expected.ContextsNoBundles[index]}} {
			got, found := SourceContext(ProjectSources{Archived: snapshots, Generated: generated, Bundles: variant.bundles}, finding)
			if (variant.want == nil) == found || (found && got != *variant.want) {
				t.Errorf("SourceContext case %d (%s %s): want %v, got %q (%v)", index, testCase.RuleId, testCase.File, variant.want, got, found)
			}
		}
	}
}

func TestSourceContextReadsVendorAttribution(t *testing.T) {
	var expected struct {
		Files map[string]string  `json:"files"`
		Out   map[string]*string `json:"out"`
	}
	if err := json.Unmarshal(readTestdata(t, "expected-vendored.json"), &expected); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for name, text := range expected.Files {
		files["/p/"+name] = text
	}
	fileSystem := vfstest.FromMap(files, true)
	for name, want := range expected.Out {
		if name == "testWithRoot" {
			continue
		}
		finding := rule.NewFinding(name, 1, 1, "deep-control-flow", "message")
		got, found := SourceContext(ProjectSources{Files: fileSystem, Root: "/p", Archived: jskit.NewSet[string](), Generated: jskit.NewSet[string]()}, finding)
		if (want == nil) == found || (found && got != *want) {
			t.Errorf("SourceContext(%s) = %q (%v), want %v", name, got, found, want)
		}
	}
}

func parseSourceAs(t *testing.T, name string, fileName string, kind core.ScriptKind) *ast.SourceFile {
	t.Helper()
	return parser.ParseSourceFile(
		ast.SourceFileParseOptions{FileName: fileName, Path: tspath.Path(fileName)},
		string(readTestdata(t, name+".txt")),
		kind,
	)
}

// TestNonAsciiAndScriptKinds replays sources with characters outside the basic plane, JavaScript and TSX files, and
// a bundled-output module, against the output of the built lib/.
func TestNonAsciiAndScriptKinds(t *testing.T) {
	expected := expectedFindings(t, "expected-extra.json")
	maxDepth, maxComplexity := 2, 3
	limits := &FunctionLimits{MaxDepth: &maxDepth, MaxComplexity: &maxComplexity}
	assertFindings(t, "flipTs", expected["flipTs"], AnalyzeFunctions(parseSourceAs(t, "extraFlip", "/p/src/a.ts", core.ScriptKindTS), "src/a.ts", nil))
	assertFindings(t, "flipJs", expected["flipJs"], AnalyzeFunctions(parseSourceAs(t, "extraFlip", "/p/src/a.js", core.ScriptKindJS), "src/a.js", nil))
	assertFindings(t, "flipTsx", expected["flipTsx"], AnalyzeFunctions(parseSourceAs(t, "extraFlip", "/p/src/a.tsx", core.ScriptKindTSX), "src/a.tsx", nil))
	assertFindings(t, "flipLimits", expected["flipLimits"], AnalyzeFunctions(parseSourceAs(t, "extraFlip", "/p/src/a.ts", core.ScriptKindTS), "src/a.ts", limits))
	assertFindings(t, "modernTs", expected["modernTs"], checkModernSyntax(parseSourceAs(t, "extraModern", "/p/src/a.ts", core.ScriptKindTS), "src/a.ts", nil))
	assertFindings(t, "modernMts", expected["modernMts"], checkModernSyntax(parseSourceAs(t, "extraModern", "/p/src/a.mts", core.ScriptKindTS), "src/a.mts", nil))
	assertFindings(t, "modernJs", expected["modernJs"], checkModernSyntax(parseSourceAs(t, "extraModern", "/p/src/a.js", core.ScriptKindJS), "src/a.js", nil))
	resolve := func(specifier string, _ string, _ *ast.Node, _ func(model.UnscannedLocation)) (string, bool) {
		if specifier == "./a.ts" {
			return "src/a.ts", true
		}
		return "", false
	}
	assertFindings(t, "emitted", expected["emitted"], checkModernSyntax(parseSourceAs(t, "extraEmitted", "/p/src/a.mjs", core.ScriptKindJS), "src/a.mjs", resolve))
	assertFindings(t, "emittedNoResolve", expected["emittedNoResolve"], checkModernSyntax(parseSourceAs(t, "extraEmitted", "/p/src/a.mjs", core.ScriptKindJS), "src/a.mjs", nil))
	assertFindings(t, "deprecatedTs", expected["deprecatedTs"], CheckDeprecatedApis(parseSourceAs(t, "extraDeprecated", "/p/src/a.ts", core.ScriptKindTS), "src/a.ts"))
	assertFindings(t, "deprecatedJs", expected["deprecatedJs"], CheckDeprecatedApis(parseSourceAs(t, "extraDeprecated", "/p/src/a.js", core.ScriptKindJS), "src/a.js"))
	resolveLocal := func(specifier string, _ string, _ *ast.Node, _ func(model.UnscannedLocation)) (string, bool) {
		if strings.HasPrefix(specifier, "./") {
			return "src/" + specifier[2:], true
		}
		return "", false
	}
	policy := func(execution model.TypescriptExecution) *model.DataAccessPolicy {
		return &model.DataAccessPolicy{
			Modules:             jskit.NewSet("pg", "mysql2", "mongodb"),
			LocalPaths:          []string{"src/db"},
			AllowedPaths:        []string{"src/data"},
			TypescriptExecution: execution,
		}
	}
	data := parseSourceAs(t, "extraData", "/p/src/service/a.ts", core.ScriptKindTS)
	assertFindings(t, "dataEmit", expected["dataEmit"], CheckDataAccess(data, "src/service/a.ts", resolveLocal, policy(model.TypescriptExecutionEmit), nil))
	assertFindings(t, "dataNode", expected["dataNode"], CheckDataAccess(data, "src/service/a.ts", resolveLocal, policy(model.TypescriptExecutionNode), nil))
}
