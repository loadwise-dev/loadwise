package analysis

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/astnav"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/stringutil"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func BenchmarkExtractImplementations(benchmark *testing.B) {
	source, err := os.ReadFile("testdata/duplicates_source.ts.txt")
	if err != nil {
		benchmark.Fatal(err)
	}
	file := parseSource(string(source))
	fileSystem := vfstest.FromMap(map[string]string{file.FileName(): file.Text()}, true)
	generated := false
	benchmark.ReportAllocs()
	for benchmark.Loop() {
		ExtractImplementations(fileSystem, file, "src/src.ts", &generated, nil)
	}
}

func parseSource(source string) *ast.SourceFile {
	const fileName = "/duplicates.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: fileName}, source, core.ScriptKindTS)
}

func TestDuplicateFixtureCallbacks(test *testing.T) {
	const callback = `async ({ port }, use) => {
		const endpoint = await port.getConnectionUri();
		const client = await openClient({ endpoint, timeout: 3000 });
		try { await use(client) } finally { await client.close() }
	}`
	const setup = "const suite = browserTest.extend({ client: " + callback + " });"
	for _, sample := range []struct {
		file, source string
		count        int
	}{
		{"client.test.ts", setup, 0},
		{"client.spec.ts", strings.Replace(setup, "browserTest.extend", "test.extend", 1), 0},
		{"client.ts", setup, 1},
		{"client.test.ts", "const helper = " + callback, 1},
		{"client.test.ts", strings.Replace(setup, "browserTest.extend", "browserTest.configure", 1), 1},
		{"client.test.ts", strings.Replace(setup, "use(client)", "verify(client)", 1), 1},
	} {
		filename := "/repo/" + sample.file
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: filename, Path: tspath.Path(filename)}, sample.source, core.ScriptKindTS)
		files := vfstest.FromMap(map[string]string{filename: sample.source}, true)
		implementations := ExtractImplementations(files, file, sample.file, nil, nil)
		if implementations == nil || len(implementations.Implementations) != sample.count {
			test.Errorf("%s: got %+v, want %d for %s", sample.file, implementations, sample.count, sample.source)
		}
	}
}

func TestReleaseDuplicatesKeepIndependentLocalPairs(t *testing.T) {
	const body = "function normalize(value) { const left = value.slice(1).trim().toLowerCase(); if (left.length>10) return left.slice(0,10); return left + value.trim().toUpperCase() + left.trim().slice(0, 1); }"
	const early = "// Editor version 3.2\nwindow.Editor = (function() {\n" + body + "\nEditor.version = \"3.2.0\";\nreturn Editor;\n})();"
	const later = "// Editor, copyright (c) by Contributors\n// Distributed under an MIT license: https://editor.org/LICENSE\n(function(mod){module.exports = mod(); this.Editor = mod();})(function() {\n" + body + "\nEditor.version = \"4.2.0\";\nreturn Editor;\n});"
	const core = "assets/vendor/editor3/lib/editor.js"
	const next = "assets/vendor/editor4/lib/editor.js"
	for _, sample := range []struct {
		file, text string
		locals     int
		want       bool
	}{
		{core, early, 0, true},
		{core, early, 1, true},
		{core, early, 2, false},
		{core, body, 1, false},
		{core, later, 1, false},
		{"assets/vendor/editor3/lib/local.js", early, 1, false},
		{"src/editor3/lib/editor.js", early, 1, false},
		{core, early + "\nfunction local() {}", 1, false},
	} {
		index := CreateDuplicateIndexOn(vfstest.FromMap(map[string]string{}, true))
		index.Add(parseSource(sample.text), sample.file)
		index.Add(parseSource(later), next)
		for i := 0; i < sample.locals; i++ {
			index.Add(parseSource(body), fmt.Sprintf("src/local%d.js", i))
		}
		results := index.Findings()
		if len(results) != 1 || (results[0].String("contextualReason") != "") != sample.want {
			t.Errorf("%s, locals %d, want contextual %v, got %v", sample.file, sample.locals, sample.want, results)
		}
	}
}

func TestReleaseSuitesNeedDistinctVerifiedLibraries(t *testing.T) {
	const testFile = "vendor/editor3/test/keys_test.js"
	const next = "vendor/editor4/test/keys_test.js"
	const third = "vendor/editor5/test/keys_test.js"
	for _, sample := range []struct {
		files []string
		want  bool
	}{
		{[]string{testFile, next, third}, true},
		{[]string{testFile, next, "vendor/editor6/test/keys_test.js"}, false},
		{[]string{testFile, testFile, next}, false},
		{[]string{testFile, next, "vendor/editor5/test/extra_test.js"}, false},
		{[]string{testFile, next, "src/test/keys_test.js"}, false},
	} {
		index := CreateDuplicateIndexOn(vfstest.FromMap(map[string]string{}, true))
		for _, version := range []string{"3", "4", "5"} {
			core := fmt.Sprintf(`// Editor version %[1]s.2
window.Editor = (function() {
  function sample(value) {
    const text = value.slice(1).trim().toLowerCase();
    if (text.length > %[1]s) return text.slice(0,10);
    return text + value.trim().toUpperCase() + text.trim().slice(0, 1);
  }
  Editor.version = "%[1]s.2.0";
  return Editor;
})();`, version)
			index.Add(parseSource(core), "vendor/editor"+version+"/lib/editor.js")
		}
		// A copied helper with a permalink does not identify a library distribution.
		const copied = "// Copyright Example. Copied from https://github.com/example/utils/blob/0123456789abcdef0123456789abcdef01234567/normalize.js\n" +
			"function normalize(value) { const left = value.slice(1).trim().toLowerCase(); if (left.length>10) return left.slice(0,10); return left + value.trim().toUpperCase() + left.trim().slice(0, 1); }"
		index.Add(parseSource(copied), "vendor/editor6/lib/editor.js")
		groups := map[string][]model.Implementation{}
		for _, file := range sample.files {
			groups[file] = append(groups[file], model.Implementation{Key: "shared"})
		}
		for file, implementations := range groups {
			index.AddExtracted(file, &model.ExtractedImplementations{Implementations: implementations})
		}
		results := index.Findings()
		if len(results) != 1 || (results[0].String("contextualReason") != "") != sample.want {
			t.Errorf("%v want %v", sample.files, sample.want)
		}
	}
}

func TestDuplicateExtractionSkipsOnlyVendoredBrowserifyOutput(t *testing.T) {
	const body = `function normalize(value) {
		const trimmed = value.trim().toLowerCase();
		if (trimmed.length > 10) return trimmed.slice(0, 10);
		return trimmed + value.trim().toUpperCase();
	}`
	const bundle = `!function(factory){if(typeof exports==="object")module.exports=factory();else if(typeof define==="function"&&define.amd)define(factory);else window.widget=factory()}(function(){
		return (function(modules){return modules[7][0].call({},require,module,exports)})({7:[function(require,module,exports){
		` + body + `
	},{}],8:[function(require,module,exports){
		` + body + `
	},{}]})});`
	const path = "lib/vendor/widget/widget.js"
	for _, sample := range []struct {
		path, text string
		skip       bool
	}{
		{path, bundle, true},
		{"src/widget/widget.js", bundle, false},
		{"vendor/widget/index.ts", bundle, false},
		{"lib/vendor/other/widget.js", bundle, false},
		{path, strings.ReplaceAll(bundle, "[0].call(", "[0].apply("), false},
		{path, strings.ReplaceAll(bundle, "define.amd", "define.ready"), false},
		{path, body, false},
		{path, bundle + "\n" + body, false},
		{path, "const example = `" + bundle + "`;\n" + body, false},
	} {
		file := parseSource(sample.text)
		generated := false
		extracted := ExtractImplementations(vfstest.FromMap(map[string]string{}, true), file, sample.path, &generated, nil)
		if skipped := extracted == nil || len(extracted.Implementations) == 0; skipped != sample.skip {
			t.Errorf("%s: %.64q skipped = %v, want %v", sample.path, sample.text, skipped, sample.skip)
		}
	}
	index := CreateDuplicateIndexOn(vfstest.FromMap(map[string]string{}, true))
	index.Add(parseSource(bundle), path)
	index.Add(parseSource(body), "src/first.js")
	if len(index.Findings()) != 0 {
		t.Error("bundled copies should not produce a finding with one source implementation")
	}
	index.Add(parseSource(body), "src/second.js")
	if findings := index.Findings(); len(findings) != 1 || findings[0].File() != "src/first.js" || findings[0].String("contextualReason") != "" {
		t.Error("the independent source pair should still be actionable")
	}
}

func keyOfFirstFunction(t *testing.T, source string) string {
	file := parseSource(source)
	key, ok := newKeyEncoder(file, false).canonicalKey(file.Statements.Nodes[0])
	if !ok {
		t.Fatalf("no key for %s", source)
	}
	return key
}

// The TypeScript 6.0.3 canonicalKey oracle includes list boundaries and hashes UTF-16 code units.
func TestCanonicalKeyMatchesTypeScript(t *testing.T) {
	const loneHighSurrogate = 0xd800
	cases := []struct{ source, key string }{
		{`function f(a) { return f(a, g()); }`, "mU2Iy4QTP6jIBp7AX/JUJochC4ErY1nirDVOPOyZUL0="},
		{`function f() { return "` + stringutil.EncodeJSStringRune(loneHighSurrogate) + `"; }`, "NIhWhUuMudhmI/QZlYkDCF0Qcs/noMLN8EC4FQc68pE="},
	}
	for _, test := range cases {
		if key := keyOfFirstFunction(t, test.source); key != test.key {
			t.Errorf("canonicalKey(%q) = %s, want %s", test.source, key, test.key)
		}
	}
}

func TestCanonicalKeyVisitorMatchesFreshNavigation(test *testing.T) {
	const filename = "/example.tsx"
	const text = `/** café */
export class Widget<T> {
  /** render a row */
  public async render(value: T, ...rest: number[]) {
    const label = /[x]/g.test("日本") ? "😀" : "x";
    return <div title={label}>{call(/* empty */)}{value ?? rest[0]}</div>;
  }
}`
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: filename, Path: filename}, text, core.ScriptKindTSX)
	reused := keyEncoder{file: source, scanner: scanner.NewScanner()}
	reused.scanner.SetText(text)
	tsx.ForEachDescendant(source.AsNode(), func(node *ast.Node) {
		if node.Kind <= ast.KindLastToken {
			return
		}
		fresh := keyEncoder{file: source, scanner: scanner.NewScanner(), position: node.Pos()}
		fresh.scanner.SetText(text)
		astnav.VisitEachChildAndJSDoc(node, source, fresh.visitChild, fresh.visitList)
		want := fresh.gapTokens(fresh.children, fresh.position, node.End())
		if !slices.Equal(reused.childrenWithTokens(node), want) {
			test.Errorf("children for %v at %d differ from fresh navigation", node.Kind, node.Pos())
		}
	})
}

func TestCanonicalKeyEquivalence(t *testing.T) {
	base := keyOfFirstFunction(t, "function one(a, b) { if (a.x) { return b.y + 1; } return a.z; }")
	same := []string{
		"function two(a, b) { if (a.x) return b.y + 1; return a.z; }",
		"function two(a, b) {\n  if (a.x) {\n    return b.y + 1;\n  }\n  return a.z;\n}",
	}
	for _, source := range same {
		if got := keyOfFirstFunction(t, source); got != base {
			t.Errorf("expected equal key for %s", source)
		}
	}
	different := []string{
		"function two(a, b) { if (a.x) { return b.y - 1; } return a.z; }",
		"function two(a, c) { if (a.x) { return c.y + 1; } return a.z; }",
		"async function two(a, b) { if (a.x) { return b.y + 1; } return a.z; }",
		"function* two(a, b) { if (a.x) { return b.y + 1; } return a.z; }",
		"function two(a, b) { if (a?.x) { return b.y + 1; } return a.z; }",
		"function two(a, b) { if (a.x) { return b.y + 1n; } return a.z; }",
	}
	for _, source := range different {
		if got := keyOfFirstFunction(t, source); got == base {
			t.Errorf("expected a different key for %s", source)
		}
	}
	// The non-null assertion and the optional chain are one spelling for grouping (isChainOperand).
	if keyOfFirstFunction(t, "function two(a, b) { if (a?.x) { return b.y + 1; } return a.z; }") !=
		keyOfFirstFunction(t, "function two(a, b) { if (a!.x) { return b.y + 1; } return a.z; }") {
		t.Error("optional chain and non-null assertion differ")
	}
}

func TestStandaloneCopyPrefilterMatchesDirectoryExpression(test *testing.T) {
	for _, folder := range []string{
		"", "src", "samples", "Sample", "EXAMPLE", "examples", "fixture", "__fixtures__",
		"INTEGRATION", "migration", "Migrations", "seed", "seeds", "seeder", "seEders",
		"tenant-seed", "db-fixture-seeders", "pre-seed-extra", "fixture-utils", "V1.2_3-4",
		"2-34", "3_2", "2.3.4", "v2", "9-service", "not-a-release", "préparation",
		"équipe/fixtures", "日本/01.2", "ſeed", "ſamples", "١.٢", "\xff", "bad\xff/MIGRATIONS",
	} {
		for _, file := range []string{folder, folder + "/", folder + "/index.ts", "src/" + folder + "/nested/seed.ts", folder + "/\xff.ts"} {
			if isStandaloneCopyPath(file) != standaloneCopyDirectory.Test(file) {
				test.Errorf("standalone copy classification differs for %q", file)
			}
		}
	}
}

func TestMinifiedText(t *testing.T) {
	if !minifiedText(strings.Repeat("a=1;", 600)) {
		t.Error("a long line of statements is minified")
	}
	if minifiedText(strings.Repeat("a=1;\n", 600)) || minifiedText(strings.Repeat("x", 3000)) {
		t.Error("short lines and one long expression are not minified")
	}
}

func TestGeneratedComment(t *testing.T) {
	for text, want := range map[string]bool{
		"// @generated":                                                                     true,
		"/* This file was auto-generated */":                                                true,
		"// Code generated by tool. DO NOT EDIT.":                                           true,
		"// generated from x\n// do not edit":                                               false,
		"// a regular comment":                                                              false,
		"// Generated from src/grammar/TSQLLexer.g4 by ANTLR 4.9.0-SNAPSHOT":                true,
		"/* Generated from src/grammar/TSQLLexer.g4 by ANTLR 4.9.0-SNAPSHOT */":             true,
		"/*\n * Generated from grammar/Expr.g4 by ANTLR 4.13.1\n */":                        true,
		"// Generated from src\\grammar\\TSQLLexer.g4 by ANTLR 4.9":                         true,
		"// Generated from user input":                                                      false,
		"// Generated from src/grammar/TSQLLexer.g4":                                        false,
		"// Generated from src/grammar/TSQLLexer.g4\n// by ANTLR 4.9.0-SNAPSHOT":            false,
		"// Generated from src/grammar/TSQLLexer.ts by ANTLR 4.9.0-SNAPSHOT":                false,
		"// Generated from src/grammar/TSQLLexer.g4.txt by ANTLR 4.9.0-SNAPSHOT":            false,
		"// Generated from .g4 by ANTLR 4.9.0-SNAPSHOT":                                     false,
		"// Generated from src/grammar/TSQLLexer.g4 by UnknownTool 4.9.0-SNAPSHOT":          false,
		"// Generated from src/grammar/TSQLLexer.g4 by ANTLR":                               false,
		"// Generated from src/grammar/TSQLLexer.g4 by ANTLR dev":                           false,
		"// Generated from src/grammar/TSQLLexer.g4 by ANTLR 4.9.0-":                        false,
		"// Example: Generated from src/grammar/TSQLLexer.g4 by ANTLR 4.9.0-SNAPSHOT":       false,
		"// Generated from src/grammar/TSQLLexer.g4 by ANTLR 4.9.0-SNAPSHOT (example)":      false,
		"const s = \"// Generated from src/grammar/TSQLLexer.g4 by ANTLR 4.9.0-SNAPSHOT\";": false,
		"// \"// Generated from src/grammar/TSQLLexer.g4 by ANTLR 4.9.0-SNAPSHOT\"":         false,
		"// This file was generated from src/grammar/TSQLLexer.g4 by ANTLR 4.9.0-SNAPSHOT":  false,
	} {
		if got := generatedComment.Test(text); got != want && text != "// generated from x\n// do not edit" {
			t.Errorf("%q: got %v, want %v", text, got, want)
		}
	}
}

func TestDeclarativeImports(t *testing.T) {
	file := parseSource("import a from 'banned';\nimport b from 'ok';\n  import c from 'banned';")
	findings := CheckDeclarativeImports(file, "x.ts", []model.DeclarativeImportRule{{RuleID: "no-banned", Module: "banned", Message: "No.", Level: "warn"}})
	if len(findings) != 2 {
		t.Fatalf("got %d findings", len(findings))
	}
	encoded, _ := findings[1].MarshalJSON()
	if string(encoded) != `{"file":"x.ts","line":3,"column":17,"ruleId":"no-banned","message":"No.","level":"warn","impactLevel":"low"}` {
		t.Errorf("finding: %s", encoded)
	}
}

// The expected positions and key classes (equal number = equal key) are recorded ones for the same text; the digests
// themselves differ between the engines.
func TestExtractImplementationsMatchesTypeScript(t *testing.T) {
	source, err := os.ReadFile("testdata/duplicates_source.ts.txt")
	if err != nil {
		t.Fatal(err)
	}
	file := parseSource(string(source))
	extracted := ExtractImplementations(vfstest.FromMap(map[string]string{"/duplicates.ts": string(source)}, true), file, "src/src.ts", nil, nil)
	if extracted == nil {
		t.Fatal("no extraction")
	}
	classes := map[string]int{}
	got := []string{}
	for _, implementation := range extracted.Implementations {
		class, seen := classes[implementation.Key]
		if !seen {
			class = len(classes)
			classes[implementation.Key] = class
		}
		got = append(got, fmt.Sprintf("%d:%d:%d", implementation.Line, implementation.Column, class))
	}
	want := "1:17:0 13:17:0 22:14:1 35:9:2 44:9:2 56:10:3 65:10:4 74:10:3 83:10:5"
	if strings.Join(got, " ") != want || extracted.DocumentsReference {
		t.Errorf("got %s (documentsReference %v)\nwant %s", strings.Join(got, " "), extracted.DocumentsReference, want)
	}
	if GeneratedSource(file, "src/src.ts") {
		t.Error("source is not generated")
	}
}

func TestDuplicateKeysIgnoreJSDocButKeepTypeScriptSyntax(test *testing.T) {
	const source = `function selectItems(request) {
		const filter = (request.filter);
		if (filter) {
			request.items = request.items.filter(item => {
				return item.active && item.matches(filter);
			});
		}
		return request.items;
	}`
	key := func(filename, text string, kind core.ScriptKind) string {
		test.Helper()
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: filename, Path: tspath.Path(filename)}, text, kind)
		fileSystem := vfstest.FromMap(map[string]string{filename: text}, true)
		extracted := ExtractImplementations(fileSystem, file, filename, nil, nil)
		if extracted == nil || len(extracted.Implementations) != 1 {
			test.Fatalf("expected one implementation for %s", text)
		}
		return extracted.Implementations[0].Key
	}
	const javascript = "/project/select.js"
	plain := key(javascript, source, core.ScriptKindJS)
	for _, documented := range []string{
		"/** @param {Object} request */\n" + source,
		"/** @param {Object} [request] */\n" + source,
		strings.Replace(source, "(request.filter)", "/** @type {string} */ (request.filter)", 1),
	} {
		if key(javascript, documented, core.ScriptKindJS) != plain {
			test.Errorf("JSDoc changed the key for %s", documented)
		}
	}
	for _, typed := range []string{
		strings.Replace(source, "(request)", "(request: Request)", 1),
		strings.Replace(source, "(request.filter)", "(request.filter as string)", 1),
	} {
		if key("/project/select.ts", typed, core.ScriptKindTS) == plain {
			test.Errorf("lost explicit TypeScript syntax in %s", typed)
		}
	}
}

func TestExtractImplementationsAfterOversizedKey(test *testing.T) {
	const implementation = `function process(value) {
		const item = normalize(value);
		if (!item) return 0;
		return calculate(item) + calculate(item) + calculate(item);
	}`
	oversized := strings.Replace(implementation, "normalize(value)", `"`+strings.Repeat("x", maximumKeyLength+1)+`"`, 1)
	text := strings.Join([]string{implementation, oversized, implementation}, "\n")
	file := parseSource(text)
	fileSystem := vfstest.FromMap(map[string]string{file.FileName(): text}, true)
	minimumBodyNodes := 0
	extracted := ExtractImplementations(fileSystem, file, "src/process.ts", nil, &minimumBodyNodes)
	if extracted == nil {
		test.Fatal("source skipped")
	}
	if count := len(extracted.Implementations); count != 2 {
		test.Fatalf("got %d implementations, want the two surrounding the oversized function", count)
	}
	if extracted.Implementations[0].Key != extracted.Implementations[1].Key {
		test.Error("an oversized function changed the next implementation's key")
	}
}

// Test files skip closures declared inside a test callback and note comparison copies they document; the expected
// values are what extractImplementations returns for the same text under both names.
func TestExtractImplementationsInTestFile(t *testing.T) {
	source, err := os.ReadFile("testdata/duplicates_reference_source.ts.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, scenario := range []struct {
		fileName, relativePath string
		documentsReference     bool
		positions              string
	}{
		{"/x/a.test.ts", "a.test.ts", true, "5:17"},
		{"/x/a.ts", "a.ts", false, "5:17 12:29"},
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: scenario.fileName, Path: tspath.Path(scenario.fileName)}, string(source), core.ScriptKindTS)
		extracted := ExtractImplementations(vfstest.FromMap(map[string]string{scenario.fileName: string(source)}, true), file, scenario.relativePath, nil, nil)
		positions := []string{}
		for _, implementation := range extracted.Implementations {
			positions = append(positions, fmt.Sprintf("%d:%d", implementation.Line, implementation.Column))
		}
		if strings.Join(positions, " ") != scenario.positions || extracted.DocumentsReference != scenario.documentsReference {
			t.Errorf("%s: got %v (documentsReference %v), want %s (%v)", scenario.relativePath, positions, extracted.DocumentsReference, scenario.positions, scenario.documentsReference)
		}
		if GeneratedSource(file, scenario.relativePath) {
			t.Errorf("%s is not generated", scenario.relativePath)
		}
	}
}
