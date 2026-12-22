package sharedmisc

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestCallerNames(t *testing.T) {
	text := "foo(1); bar<T>(x); baz?.(); a.qux (); 12abc(); x1y2(); 3(); fooBar\n(); notCall; if (x) {}"
	got := CallerNames("a.ts", text).Values()
	want := []string{"foo", "bar", "baz", "qux", "abc", "x1y2", "fooBar", "if"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("CallerNames = %v, want %v", got, want)
	}
}

func TestCallerNameBoundaries(t *testing.T) {
	for _, example := range []struct {
		text string
		want []string
	}{
		{"longRejectedName; $first(); 123abc(); 456(); thing_2?. (1); q.$last<T>(); $first();", []string{"$first", "abc", "thing_2", "$last"}},
		{"αfoo(); helloβ(); 日本語$bar\u00a0<Thing>(); föö(); x😀tail?.\u2028(1); Aé9inner();", []string{"foo", "$bar", "tail", "inner"}},
		{"123456; 12$_(x); foo?.not(x); wordwith$inner; more? .(); before after();", []string{"$_", "not", "after"}},
	} {
		if got := CallerNames("caller.ts", example.text).Values(); !slices.Equal(got, example.want) {
			t.Errorf("caller names in %q = %q, want %q", example.text, got, example.want)
		}
	}
}

func TestTestPathKindOf(t *testing.T) {
	for _, example := range []struct {
		file string
		want TestPathKind
	}{
		{"src/a.test.ts", TestPathTestFile},
		{"src/__tests__/a.ts", TestPathTestDirectory},
		{"src/fixtures/a.ts", TestPathFixture},
		{"packages/test-utils/a.ts", TestPathHelper},
		{"src/jest.setup.ts", TestPathHelper},
		{"src/a.e2e-spec.ts", TestPathE2E},
		{"cypress/a.ts", TestPathE2E},
		{"src\\FIXTURES\\a.ts", TestPathFixture},
		{"src/a.ts", TestPathNone},
	} {
		if got := TestPathKindOf(example.file); got != example.want {
			t.Errorf("TestPathKindOf(%q) = %q, want %q", example.file, got, example.want)
		}
	}
	if !HasTestCaseFileName("a.int-spec.mjs") || HasTestCaseFileName("a.setup.ts") {
		t.Error("HasTestCaseFileName")
	}
}

func TestGeneratedAndVendoredPaths(t *testing.T) {
	for file, want := range map[string]bool{
		"src/generated/a.ts": true, "src/a.gen.ts": true, "src/a.generated.tsx": true, "a.min.js": true,
		"src/regenerated.ts": false, "src/a.ts": false,
	} {
		if got := IsGeneratedPath(file); got != want {
			t.Errorf("IsGeneratedPath(%q) = %v", file, got)
		}
	}
	for file, want := range map[string]bool{"vendor/a.js": true, "a/b.min.mjs": true, "a/vendors/b.js": false} {
		if got := IsVendoredMinified(file); got != want {
			t.Errorf("IsVendoredMinified(%q) = %v", file, got)
		}
	}
}

func TestComponentOfScript(t *testing.T) {
	if component, ok := ComponentOfScript("/p/A.vue.loadwise-script.ts"); !ok || component != "/p/A.vue" {
		t.Errorf("got %q %v", component, ok)
	}
	if _, ok := ComponentOfScript("/p/A.vue.ts"); ok {
		t.Error("an ordinary file is not a script")
	}
	// The pattern ignores case, lastIndexOf does not: slice(0, -1) drops the last character.
	if component, ok := ComponentOfScript("/p/A.vue.LOADWISE-SCRIPT.ts"); !ok || component != "/p/A.vue.LOADWISE-SCRIPT.t" {
		t.Errorf("got %q %v", component, ok)
	}
}

func TestBlankScriptText(t *testing.T) {
	if got := blankScriptText("ab\r\n\u2028é\U0001F600x"); got != "  \r\n\u2028    " {
		t.Errorf("got %q", got)
	}
	if got := jskit.Length(blankScriptText("é\U0001F600")); got != jskit.Length("é\U0001F600") {
		t.Errorf("blanking changed the UTF-16 length to %d", got)
	}
}

func TestToComponentFinding(t *testing.T) {
	related := rule.NewObject().Set("file", "/p/B.svelte.loadwise-script.tsx").Set("line", 1)
	finding := rule.NewFinding("/p/A.vue.loadwise-script.ts", 3, 4, "rule", "message")
	finding.Set("fix", "plan").Set("related", []*rule.Object{related, rule.NewObject().Set("file", "/p/c.ts")})
	ToComponentFinding(finding, "/p/other.ts")
	if finding.File() != "/p/A.vue" {
		t.Errorf("file = %q", finding.File())
	}
	if _, has := finding.Get("fix"); has {
		t.Error("the fix survived")
	}
	if got, _ := related.Get("file"); got != "/p/B.svelte" {
		t.Errorf("related file = %v", got)
	}
}

func TestUsesComponentFramework(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{
		"/repo/package.json":          `{"devDependencies": {"nuxt": "3"}}`,
		"/repo/apps/web/package.json": `{"dependencies": {"react": "1"}}`,
		"/other/package.json":         `[]`,
	}, true)
	if !UsesComponentFramework(fileSystem, "/repo/apps/web", nil) {
		t.Error("the parent manifest declares nuxt")
	}
	if UsesComponentFramework(fileSystem, "/other", nil) {
		t.Error("an array manifest declares nothing")
	}
}

func TestPackageManifestFields(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{
		"/repo/package.json": `{"private": true, "main": "server.js", "bin": {"cli": "bin/cli.js"},
			"scripts": {"build": "node scripts/build.mjs", "copy": "tsx tools/copy.ts", "start": "node tools/copy.ts"},
			"dependencies": {"next": "1", "b": "2"}, "peerDependencies": {"a": "3", "b": "9"}}`,
		"/repo/src/a.ts": "",
	}, true)
	entry := PrivateNodeEntry(fileSystem, "/repo/src/a.ts")
	if entry == nil || entry.File != "/repo/server.js" {
		t.Fatalf("entry = %+v", entry)
	}
	// peer, regular, optional: the first position of a key wins, the last value wins.
	if got := strings.Join(entry.Dependencies.Keys(), ","); got != "a,b,next" {
		t.Errorf("dependency order = %s", got)
	}
	if value, _ := entry.Dependencies.Get("b"); value != "2" {
		t.Errorf("b = %q", value)
	}
	if !PackageUsesNext(fileSystem, "/repo/src/a.ts") {
		t.Error("next is a dependency")
	}
	if !IsPackageToolingEntry(fileSystem, "/repo/scripts/build.mjs") {
		t.Error("build.mjs is an operator script entry")
	}
	if IsPackageToolingEntry(fileSystem, "/repo/tools/copy.ts") {
		t.Error("copy.ts is also started by another script")
	}
}

func TestTestPathKindInProject(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{
		"/repo/package.json":             `{}`,
		"/repo/src/a.spec.ts":            "",
		"/repo/packages/test-utils/x.ts": "",
	}, true)
	if got := TestPathKindInProject(fileSystem, "/repo/src/a.spec.ts", nil); got != TestPathTestFile {
		t.Errorf("got %q", got)
	}
	if got := TestPathKindInProject(fileSystem, "src/__tests__/a.ts", nil); got != TestPathTestDirectory {
		t.Errorf("relative path: got %q", got)
	}
	if got := TestPathKindInProject(fileSystem, "/nowhere/a.ts", func(string) string { return "a.e2e.ts" }); got != TestPathE2E {
		t.Errorf("no package root: got %q", got)
	}
	if got := WorkspaceScopedPath(fileSystem, "/repo/src/a.ts", nil); got != "repo/src/a.ts" && got != "src/a.ts" {
		t.Errorf("scoped path = %q", got)
	}
}

func classifiedFile(t *testing.T, files map[string]string, path string) (*ExecutionContext, *ast.SourceFile) {
	t.Helper()
	fileSystem := vfstest.FromMap(files, true)
	host := compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil)
	options := tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue}, []string{path}, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: options, Host: host, SingleThreaded: core.TSTrue})
	file := program.GetSourceFile(path)
	return ClassifyExecutionContext(fileSystem, file, program), file
}

func TestClassifyExecutionContext(t *testing.T) {
	for _, example := range []struct {
		name    string
		files   map[string]string
		path    string
		runtime ExecutionRuntime
		reasons string
	}{
		{"test", map[string]string{"/repo/package.json": "{}", "/repo/src/a.test.ts": "export {}"}, "/repo/src/a.test.ts",
			RuntimeTestFixture, "test-fixture path or filename"},
		{"shebang and tooling", map[string]string{"/repo/package.json": "{}", "/repo/scripts/a.ts": "#!/usr/bin/env node\nexport {}"}, "/repo/scripts/a.ts",
			RuntimeCLITooling, "node shebang,cli/tooling path"},
		{"bin", map[string]string{"/repo/package.json": `{"bin": "src/cli.js"}`, "/repo/src/cli.ts": "export {}"}, "/repo/src/cli.ts",
			RuntimeCLITooling, "package.json bin entry,CLI-only package manifest"},
		{"browser", map[string]string{"/repo/package.json": `{"dependencies": {"react": "1"}}`, "/repo/src/components/a.tsx": "'use client'\nimport r from 'react'\nexport {}"}, "/repo/src/components/a.tsx",
			RuntimeBrowser, ".tsx/.jsx extension,'use client' directive,UI framework import,browser path,browser-only package manifest"},
		{"server", map[string]string{"/repo/package.json": "{}", "/repo/src/a.ts": "import fs from 'node:fs'\nexport {}"}, "/repo/src/a.ts",
			RuntimeNodeServer, "node/server import"},
		{"route", map[string]string{"/repo/package.json": "{}", "/repo/app/x/route.ts": "export {}"}, "/repo/app/x/route.ts",
			RuntimeNodeServer, "server route handler file"},
		{"unknown", map[string]string{"/repo/package.json": "{}", "/repo/src/a.ts": "export {}"}, "/repo/src/a.ts",
			RuntimeUnknown, ""},
	} {
		got, _ := classifiedFile(t, example.files, example.path)
		if got.Runtime != example.runtime || strings.Join(got.Reasons, ",") != example.reasons {
			t.Errorf("%s: got %s [%s], want %s [%s]", example.name, got.Runtime, strings.Join(got.Reasons, ","), example.runtime, example.reasons)
		}
	}
}

func TestHasUseClientDirective(t *testing.T) {
	_, file := classifiedFile(t, map[string]string{"/repo/a.ts": "'use strict'\n'use client'\nexport {}"}, "/repo/a.ts")
	if !HasUseClientDirective(file) {
		t.Error("the directive follows another directive")
	}
	_, file = classifiedFile(t, map[string]string{"/repo/a.ts": "export {}\n'use client'"}, "/repo/a.ts")
	if HasUseClientDirective(file) {
		t.Error("a string after a statement is no directive")
	}
}

func constReferenceChecker(t *testing.T, text string) (*ast.SourceFile, *checker.Checker) {
	t.Helper()
	const path = "/repo/a.ts"
	fileSystem := vfstest.FromMap(map[string]string{path: text}, true)
	host := compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil)
	options := tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue}, []string{path}, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: options, Host: host, SingleThreaded: core.TSTrue})
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	return program.GetSourceFile(path), typeChecker
}

func TestSingleUseConstValue(t *testing.T) {
	file, typeChecker := constReferenceChecker(t, `
const inner = { a: 1 };
const outer = (inner as object);
use(outer);
const shared = [1];
use(shared);
use2(shared);
export const exported = {};
use(exported);
`)
	uses := map[string]*ast.Node{}
	for _, statement := range file.Statements.Nodes {
		if statement.Kind == ast.KindExpressionStatement {
			argument := statement.Expression().Arguments()[0]
			uses[argument.Text()] = argument
		}
	}
	if got := SingleUseConstValue(uses["outer"], typeChecker, nil); got == nil || got.Kind != ast.KindObjectLiteralExpression {
		t.Errorf("outer: got %v", got)
	}
	if got := SingleUseConstValue(uses["shared"], typeChecker, nil); got != nil {
		t.Error("a const with two uses is not single use")
	}
	if got := SingleUseConstValue(uses["exported"], typeChecker, nil); got != nil {
		t.Error("an exported const can change through its export")
	}
	byName := IdentifiersByName(file.AsNode())
	if identifiers, _ := byName.Get("shared"); len(identifiers) != 3 {
		t.Errorf("shared appears %d times", len(identifiers))
	}
	if got := strings.Join(byName.Keys()[:2], ","); got != "inner,a" {
		t.Errorf("first names = %s", got)
	}
}

func TestOutermostAndUnwrapExpression(t *testing.T) {
	file, _ := constReferenceChecker(t, "((value as any)!);")
	inner := file.Statements.Nodes[0].Expression()
	value := UnwrapExpression(inner)
	if value.Kind != ast.KindIdentifier {
		t.Fatalf("unwrapped to %v", value.Kind)
	}
	if got := OutermostExpression(value); got != inner {
		t.Error("outermost expression is the whole parenthesized chain")
	}
	if UnwrapExpression(nil) != nil {
		t.Error("nil stays nil")
	}
	if !IsTypeOnlyReference(findIdentifier(t, "let x: typeof value; const value = 1;", "value")) {
		t.Error("typeof reference is type only")
	}
}

func findIdentifier(t *testing.T, text string, name string) *ast.Node {
	t.Helper()
	file, _ := constReferenceChecker(t, text)
	var found *ast.Node
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if node.Kind == ast.KindIdentifier && node.Text() == name && found == nil {
			found = node
			return true
		}
		return node.ForEachChild(visit)
	}
	file.AsNode().ForEachChild(visit)
	return found
}

func TestSingleUseConstValueCachesPerProgram(t *testing.T) {
	const path = "/repo/a.ts"
	fileSystem := vfstest.FromMap(map[string]string{path: "const inner = { a: 1 };\nuse(inner);\nconst many = [1];\nuse(many);\nuse(many);\n"}, true)
	host := compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil)
	options := tsoptions.NewParsedCommandLine(&core.CompilerOptions{NoLib: core.TSTrue}, []string{path}, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: options, Host: host, SingleThreaded: core.TSTrue})
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	t.Cleanup((&rule.Program{TS: program, Checker: typeChecker}).Track())
	file := program.GetSourceFile(path)
	use := func(index int) *ast.Node { return file.Statements.Nodes[index].Expression().Arguments()[0] }
	for round := 0; round < 2; round++ {
		if got := SingleUseConstValue(use(1), typeChecker, nil); got == nil || got.Kind != ast.KindObjectLiteralExpression {
			t.Errorf("round %d: single use const = %v", round, got)
		}
		if got := SingleUseConstValue(use(3), typeChecker, nil); got != nil {
			t.Errorf("round %d: a const used twice resolved to %v", round, got)
		}
	}
	if cache := scopeIdentifierCache(typeChecker); len(cache) != 1 {
		t.Errorf("one scope should be cached, got %d", len(cache))
	}
}

func TestExtractComponentScript(t *testing.T) {
	text := "<template><p>é😀</p></template>\n<script lang=\"ts\">\nconst a = 1;\n</script>\n<style>.a{}</style>\n"
	extracted, err := ExtractComponentScript("/p/A.vue", text)
	if err != nil || extracted == nil {
		t.Fatalf("extract = %v, %v", extracted, err)
	}
	blanks := func(count int) string { return strings.Repeat(" ", count) }
	// 'é' is one UTF-16 unit and '😀' two, so the first line keeps its UTF-16 length with fewer bytes.
	want := blanks(jskit.Length("<template><p>é😀</p></template>")) + "\n" + blanks(len(`<script lang="ts">`)) +
		"\nconst a = 1;\n" + blanks(len("</script>")) + "\n" + blanks(len("<style>.a{}</style>")) + "\n" + moduleMarker
	if extracted.Extension != ".ts" || extracted.Text != want {
		t.Errorf("extracted = %q, want %q", extracted.Text, want)
	}
	if tsxLength := jskit.Length(extracted.Text); tsxLength != jskit.Length(text)+len("\nexport {};\n") {
		t.Errorf("UTF-16 length %d, want %d", tsxLength, jskit.Length(text)+len("\nexport {};\n"))
	}
	if none, err := ExtractComponentScript("/p/B.vue", "<template><p/></template>"); none != nil || err != nil {
		t.Errorf("a component without a script has no extraction: %v %v", none, err)
	}
	if !IsInComponentScript("/p/A.vue", text, strings.Index(text, "const")) || IsInComponentScript("/p/A.vue", text, 0) {
		t.Error("IsInComponentScript disagrees with the script block")
	}
}

// test/shared/analysis/caller-name-inventory.test.ts: a long identifier that is never called must not be rescanned.
func TestCallerNamesOfLongIdentifiers(t *testing.T) {
	identifier := strings.Repeat("item2", 10_000)
	text := identifier + "; obj.$read2?.(key); _load<T>(); obj.$read2(key);"
	if got := CallerNames("inventory.ts", text).Values(); !slices.Equal(got, []string{"$read2", "_load"}) {
		t.Errorf("caller names %q", got)
	}
	started := time.Now()
	if got := CallerNames("inventory.ts", strings.Repeat("item2", 100_000)).Values(); len(got) != 0 || time.Since(started) > 10*time.Second {
		t.Errorf("%q after %v", got, time.Since(started))
	}
}
