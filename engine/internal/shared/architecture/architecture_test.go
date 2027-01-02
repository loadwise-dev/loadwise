package architecture

import (
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parse(t *testing.T, source string) *ast.SourceFile {
	t.Helper()
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/project/a.ts", Path: "/project/a.ts"}, source, core.ScriptKindTS)
}

func findNode(file *ast.SourceFile, test func(node *ast.Node) bool) *ast.Node {
	var found *ast.Node
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if found == nil && test(node) {
			found = node
		}
	})
	return found
}

func TestBindingNamesSkipsHolesInNestedPatterns(t *testing.T) {
	file := parse(t, "const [, { id: first }, , [ , second ], ...rest] = rows;")
	pattern := findNode(file, ast.IsArrayBindingPattern)
	var names []string
	for _, binding := range BindingNames(pattern) {
		names = append(names, binding.Text())
	}
	if want := []string{"first", "second", "rest"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("binding names %v, want %v", names, want)
	}
}

func TestPosixPathHelpersMatchNode(t *testing.T) {
	normalizeCases := map[string]string{
		"":               ".",
		"a/b/../c/":      "a/c/",
		"./a//b":         "a/b",
		"/a/../..":       "/",
		"../x":           "../x",
		"a/..":           ".",
		"a/../":          "./",
		"/a/b/./c/":      "/a/b/c/",
		"a/b/../../../c": "../c",
	}
	for input, expected := range normalizeCases {
		if actual := nodepath.Posix.Normalize(input); actual != expected {
			t.Errorf("nodepath.Posix.Normalize(%q) = %q, want %q", input, actual, expected)
		}
	}
	if actual := nodepath.Posix.Join("a", "b/"); actual != "a/b/" {
		t.Errorf("posixJoin keeps the trailing slash: got %q", actual)
	}
	if actual := nodepath.Posix.Join(); actual != "." {
		t.Errorf("nodepath.Posix.Join() = %q", actual)
	}
	if actual := nodepath.Posix.Join("", ""); actual != "." {
		t.Errorf("posixJoin of empty parts = %q", actual)
	}
	if actual := nodepath.Posix.Join("src/a.ts", "../b"); actual != "src/b" {
		t.Errorf("posixJoin = %q", actual)
	}
	dirnameCases := map[string]string{"": ".", "a": ".", "/a": "/", "a/b/": "a", "/a/b": "/a", "a/b/c": "a/b", "//": "/"}
	for input, expected := range dirnameCases {
		if actual := nodepath.Posix.Dirname(input); actual != expected {
			t.Errorf("nodepath.Posix.Dirname(%q) = %q, want %q", input, actual, expected)
		}
	}
	if !nodepath.Win32.IsAbsolute(`C:\x`) || !nodepath.Win32.IsAbsolute(`\x`) || nodepath.Win32.IsAbsolute("C:x") || nodepath.Win32.IsAbsolute("x/y") {
		t.Error("win32IsAbsolute")
	}
}

func TestSpecifierHeads(t *testing.T) {
	cases := map[string]bool{
		"file:///x": true, "FILE:x": true, "/abs": true, `C:\x`: true, `\\server`: true, "./rel": false, "": false, "ﬁle:": false,
	}
	for head, expected := range cases {
		if actual := IsAbsoluteSpecifierHead(head); actual != expected {
			t.Errorf("IsAbsoluteSpecifierHead(%q) = %v", head, actual)
		}
	}
	file := parse(t, "load(`./locales/${name}`); load('./a/' + name); load('/root/' + a + b); load('rel/' + a + b); load(a + b);")
	var heads []string
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			heads = append(heads, SpecifierHead(tsx.Arguments(node)[0]))
		}
	})
	expected := []string{"./locales/", "./a/", "/root/", "", ""}
	if !reflect.DeepEqual(heads, expected) {
		t.Errorf("SpecifierHead = %q, want %q", heads, expected)
	}
}

func TestResolvedPathFollowsConst(t *testing.T) {
	file := parse(t, "const target = './x.js'; function f(target) { import(target); } import(target);")
	var calls []*ast.Node
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			calls = append(calls, node)
		}
	})
	inner := ResolvedPath(tsx.Arguments(calls[0])[0])
	if ast.IsStringLiteral(inner) {
		t.Error("a parameter shadows the const")
	}
	outer := ResolvedPath(tsx.Arguments(calls[1])[0])
	if !ast.IsStringLiteral(outer) || outer.Text() != "./x.js" {
		t.Errorf("the const initializer should be followed, got kind %v", outer.Kind)
	}
}

func TestStartsInTemporaryDirectory(t *testing.T) {
	file := parse(t, "a(`${os.tmpdir()}/x.mjs`); a(path.join(os.tmpdir(), 'x')); a(`./${tmpdir()}`); a(path.join('a', 'b'));")
	var results []bool
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "a" {
			results = append(results, StartsInTemporaryDirectory(tsx.Arguments(node)[0]))
		}
	})
	if !reflect.DeepEqual(results, []bool{true, true, false, false}) {
		t.Errorf("StartsInTemporaryDirectory = %v", results)
	}
}

func TestFileMatchLoadGlob(t *testing.T) {
	file := parse(t, "import.meta.glob(['./a/*.ts', '!./a/skip.ts', '/root/*.ts', '@/x/**/*.ts'], { eager: true }); import.meta.glob(pattern); import.meta.glob('./a/*.ts', { base: './z' });")
	var calls []*ast.Node
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			calls = append(calls, node)
		}
	})
	first := FileMatchLoad(calls[0], "src/pages/index.ts", nil)
	if first.FileMatch == nil || first.FileMatch.Kind != model.FileMatchKindGlob {
		t.Fatalf("expected a glob match, got %+v", first)
	}
	if !reflect.DeepEqual(first.FileMatch.Include, []string{"src/pages/a/*.ts", "/root/*.ts", "**/x/**/*.ts"}) ||
		!reflect.DeepEqual(first.FileMatch.Exclude, []string{"src/pages/a/skip.ts"}) {
		t.Errorf("include = %v, exclude = %v", first.FileMatch.Include, first.FileMatch.Exclude)
	}
}

func TestGlobImportsThroughSuffixAliases(t *testing.T) {
	paths := collections.NewOrderedMapFromList([]collections.MapEntry[string, []string]{
		{Key: "*", Value: []string{"catchall/*"}},
		{Key: "*.view", Value: []string{"src/*.tsx"}},
		{Key: "admin/*.view", Value: []string{"private/*.tsx"}},
		{Key: "*.external", Value: []string{"../outside/*"}},
	})
	resolver := model.ModuleResolver{OptionsFor: func(string) *core.CompilerOptions {
		return &core.CompilerOptions{Paths: paths, PathsBasePath: "/project"}
	}}
	source := parse(t, "import.meta.glob(['pages/*.view', 'admin/*.view'])")
	aliases := TsconfigAliasPaths(resolver, source.FileName(), "a.ts")
	for _, pattern := range []string{"pages/*.other", "pages/*.external"} {
		if targets, matched := aliases(pattern); matched {
			t.Errorf("%q unexpectedly resolved to %v", pattern, targets)
		}
	}
	load := FileMatchLoad(findNode(source, ast.IsCallExpression), "a.ts", aliases)
	files := []string{"a.ts", "src/pages/home.tsx", "private/users.tsx", "src/admin/users.tsx", "other/pages/home.tsx"}
	usages := make([]model.ModuleUsage, len(files))
	usages[0].DynamicUnresolved = []model.DynamicLoadSite{PatternCallSite(Position{}, files[0], load)}
	want := []model.ModuleImport{
		{To: "src/pages/home.tsx", Names: model.ImportedNames{All: true}},
		{To: "private/users.tsx", Names: model.ImportedNames{All: true}},
	}
	if got := FileMatchImports(files, usages, nil); !reflect.DeepEqual(got, want) {
		t.Errorf("glob imports = %+v, want %+v", got, want)
	}
}

func TestFileMatchLoadGlobOutcomes(t *testing.T) {
	file := parse(t, "import.meta.glob(pattern); import.meta.glob('./a/*.ts', { base: './z' }); import.meta.glob(['./a/*.ts', '!./a/skip.ts']); import.meta.glob('lib/*.ts');")
	var calls []*ast.Node
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			calls = append(calls, node)
		}
	})
	if !FileMatchLoad(calls[0], "src/a.ts", nil).Unresolvable {
		t.Error("a non-literal pattern is unresolvable")
	}
	based := FileMatchLoad(calls[1], "src/a.ts", nil)
	if based.Unmatched == nil || based.Unmatched.Directory != "." || based.Unmatched.Pattern != "./a/*.ts" {
		t.Errorf("a base option widens the call, got %+v", based)
	}
	listed := FileMatchLoad(calls[2], "src/a.ts", nil)
	if listed.FileMatch == nil || !reflect.DeepEqual(listed.FileMatch.Include, []string{"src/a/*.ts"}) || !reflect.DeepEqual(listed.FileMatch.Exclude, []string{"src/a/skip.ts"}) {
		t.Errorf("listed = %+v", listed.FileMatch)
	}
	bare := FileMatchLoad(calls[3], "src/a.ts", nil)
	if bare.Unmatched == nil || bare.Unmatched.Directory != "." {
		t.Errorf("a bare pattern could point anywhere, got %+v", bare)
	}
}

func TestPatternCallSite(t *testing.T) {
	position := Position{Line: 3, Column: 5}
	unresolvable := PatternCallSite(position, "src/a.ts", FileMatchLoadResult{Unresolvable: true})
	if unresolvable.Directory != nil || unresolvable.Line != 3 || unresolvable.Column != 5 {
		t.Errorf("unresolvable site = %+v", unresolvable)
	}
	unmatched := PatternCallSite(position, "src/a.ts", unmatchedLoad("src", "x"))
	if unmatched.Directory == nil || *unmatched.Directory != "src" || unmatched.UnresolvedPattern == nil || *unmatched.UnresolvedPattern != "x" {
		t.Errorf("unmatched site = %+v", unmatched)
	}
	matched := PatternCallSite(position, "src/pages/a.ts", FileMatchLoadResult{FileMatch: &FileMatch{Kind: model.FileMatchKindGlob}})
	if matched.Directory == nil || *matched.Directory != "src/pages" || matched.FileMatch == nil {
		t.Errorf("matched site = %+v", matched)
	}
}

func TestContextLoad(t *testing.T) {
	file := parse(t, "require.context('./sub/', false, /\\.ts$/); require.context('@/dir/', true); require.context('lib'); require.context('./x', true, /(a)(b)(c)(d)/);")
	var calls []*ast.Node
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			calls = append(calls, node)
		}
	})
	first := FileMatchLoad(calls[0], "src/a.ts", nil)
	if first.FileMatch == nil || first.FileMatch.Directory != "src/sub" || first.FileMatch.Recursive || *first.FileMatch.Source != `\.ts$` || *first.FileMatch.Flags != "" {
		t.Errorf("first = %+v", first.FileMatch)
	}
	alias := FileMatchLoad(calls[1], "src/a.ts", nil)
	if alias.FileMatch == nil || alias.FileMatch.Directory != "dir" || !alias.FileMatch.AnyDepth {
		t.Errorf("alias = %+v", alias.FileMatch)
	}
	bare := FileMatchLoad(calls[2], "src/a.ts", nil)
	if bare.Unmatched == nil || bare.Unmatched.Directory != "." || bare.Unmatched.Pattern != "lib" {
		t.Errorf("bare = %+v", bare)
	}
	overBudget := FileMatchLoad(calls[3], "src/a.ts", nil)
	if overBudget.Unmatched == nil || overBudget.Unmatched.Directory != "src/x" {
		t.Errorf("a pattern over the group budget is not run, got %+v", overBudget)
	}
}

func TestContextDirectory(t *testing.T) {
	cases := map[string]string{"./": "src", "./sub/": "src/sub", "./sub": "src/sub", "../": "."}
	for written, expected := range cases {
		if actual := contextDirectory("src/a.ts", written); actual != expected {
			t.Errorf("contextDirectory(%q) = %q, want %q", written, actual, expected)
		}
	}
}

func TestBacktrackingBudget(t *testing.T) {
	cases := []struct {
		source string
		within bool
	}{
		{`^\./.*\.ts$`, true},
		{`^\./(a|b)\.ts$`, true},
		{`(a)(b)(c)(d)`, false},
		{`((a))`, false},
		{`(?=a)b`, false},
		{`^(a)\1$`, false},
		{`^a.{0,30}.{0,30}.{0,30}$`, false},
		{`.*a`, true},
		{`.*a.*b`, false},
		{`^.*a.*b$`, true},
		{`[(][(][(][(]`, true},
		{`a|b.*c.*d`, false},
		{`(a)*`, false},
	}
	for _, testCase := range cases {
		if actual := isWithinBacktrackingBudget(testCase.source); actual != testCase.within {
			t.Errorf("isWithinBacktrackingBudget(%q) = %v, want %v", testCase.source, actual, testCase.within)
		}
	}
	long := make([]byte, 201)
	for index := range long {
		long[index] = 'a'
	}
	if isWithinBacktrackingBudget(string(long)) {
		t.Error("a pattern over 200 units is not run")
	}
}

func TestQuantifierKind(t *testing.T) {
	cases := map[string]quantifierKindName{
		"?": quantifierOptional, "*": quantifierVariable, "+": quantifierVariable, "{3}": quantifierFixed,
		"{2,2}": quantifierFixed, "{2,}": quantifierVariable, "{0,1}": quantifierOptional, "{1,5}": quantifierVariable,
	}
	for quantifier, expected := range cases {
		if actual := quantifierKind(quantifier); actual != expected {
			t.Errorf("quantifierKind(%q) = %v, want %v", quantifier, actual, expected)
		}
	}
}

func TestSafeRegexRejectsInvalid(t *testing.T) {
	if !isSafeRegex(`^\./a\.ts$`, "i") {
		t.Error("a plain pattern is safe")
	}
	if isSafeRegex(`^(`, "") {
		t.Error("a pattern that does not compile is not run")
	}
}

func TestPackageDirectoryOf(t *testing.T) {
	directories := []string{"packages/a", "packages/a/sub", "other"}
	if actual := packageDirectoryOf("packages/a/sub/x.ts", directories); actual != "packages/a/sub" {
		t.Errorf("nearest = %q", actual)
	}
	if actual := packageDirectoryOf("packages/ab/x.ts", directories); actual != "" {
		t.Errorf("a sibling prefix does not count, got %q", actual)
	}
}

func TestCreateMatcherContext(t *testing.T) {
	source := `^\./.*\.vue$`
	match := FileMatch{Kind: model.FileMatchKindContext, Directory: "src/views", Recursive: false, Source: &source}
	matches := createMatcher(match, "")
	if !matches("src/views/a.vue") || matches("src/views/sub/a.vue") || matches("src/views/a.ts") || matches("src/other/a.vue") {
		t.Error("context matcher")
	}
	anyDepth := FileMatch{Kind: model.FileMatchKindContext, Directory: "views", Recursive: true, AnyDepth: true}
	deep := createMatcher(anyDepth, "")
	if !deep("packages/app/views/a.ts") || deep("packages/app/viewsx/a.ts") {
		t.Error("any-depth matcher")
	}
}

func TestFileMatchImportsOrderAndSelfExclusion(t *testing.T) {
	files := []string{"src/a.ts", "src/pages/x.ts", "src/pages/y.ts", "src/pages/z.ts"}
	glob := &FileMatch{Kind: model.FileMatchKindGlob, Include: []string{"src/pages/*.ts"}, Exclude: []string{"src/pages/y.ts"}}
	site := model.DynamicLoadSite{FileMatch: glob}
	usages := []model.ModuleUsage{{DynamicUnresolved: []model.DynamicLoadSite{site}}, {}, {}, {}}
	imports := FileMatchImports(files, usages, nil)
	var targets []string
	for _, item := range imports {
		targets = append(targets, item.To)
		if !item.Names.All {
			t.Error("a pattern call imports every export")
		}
	}
	if !reflect.DeepEqual(targets, []string{"src/pages/x.ts", "src/pages/z.ts"}) {
		t.Errorf("imports = %v", targets)
	}
	selfCalling := []model.ModuleUsage{{}, {DynamicUnresolved: []model.DynamicLoadSite{site}}, {}, {}}
	imports = FileMatchImports(files, selfCalling, nil)
	targets = nil
	for _, item := range imports {
		targets = append(targets, item.To)
	}
	if !reflect.DeepEqual(targets, []string{"src/pages/z.ts"}) {
		t.Errorf("a call does not load the file it is written in: %v", targets)
	}
}

func TestUnresolvedProjectPaths(t *testing.T) {
	unresolved := []model.UnresolvedImport{
		{Specifier: "./missing"},
		{Specifier: "./other"},
		{Specifier: "./style.css"},
		{Specifier: "@/lib/x"},
		{Specifier: "#imports"},
		{Specifier: "pkg"},
		{Specifier: "@/gen/y", AliasTargets: []string{"packages/a/src/gen/y", "packages/b/gen/y"}},
		{Specifier: "~/empty", AliasTargets: []string{}},
		{Specifier: "../up/x"},
	}
	paths := UnresolvedProjectPaths("src/pages/a.ts", unresolved, func(specifier string) bool { return specifier == "@/lib/x" })
	var directories []string
	for _, path := range paths {
		directories = append(directories, path.Directory)
	}
	if !reflect.DeepEqual(directories, []string{"src/pages", "packages/a/src/gen", "packages/b/gen", "src/up"}) {
		t.Errorf("directories = %v", directories)
	}
	if paths[0].Specifier != "./missing" {
		t.Errorf("the first import to name a folder wins, got %q", paths[0].Specifier)
	}
	reason := UnresolvedReason(paths[0])
	expected := "The import of `./missing` in src/pages/a.ts could not be resolved, so usage of files here may be missing."
	if reason != expected {
		t.Errorf("reason = %q", reason)
	}
}

func TestWithAliasTargets(t *testing.T) {
	unresolved := []model.UnresolvedImport{{Specifier: "@/a"}, {Specifier: "b"}}
	if same := WithAliasTargets(unresolved, nil); &same[0] != &unresolved[0] {
		t.Error("no alias paths returns the list itself")
	}
	aliased := WithAliasTargets(unresolved, func(specifier string) ([]string, bool) {
		if specifier == "@/a" {
			return nil, true
		}
		return nil, false
	})
	if aliased[0].AliasTargets == nil || len(aliased[0].AliasTargets) != 0 || aliased[1].AliasTargets != nil {
		t.Errorf("an empty alias target list stays defined: %+v", aliased)
	}
	if unresolved[0].AliasTargets != nil {
		t.Error("the input items are not changed")
	}
}

func TestTraversalLeaf(t *testing.T) {
	cases := []struct {
		source string
		loops  int
		leaf   bool
	}{
		{"if (a < b) { a = b; }", 2, true},
		{"if (a < b) a = b;", 2, true},
		{"if (a < b) { a = b; }", 1, false},
		{"if (a < b) { a = b; } else { c = 1; }", 2, false},
		{"if (a < a) { a = a; }", 2, false},
		{"if (best[i] > best[j]) { best[i] = best[j]; }", 2, true},
		{"if (!seen[item]) { seen[item] = true; out.push(item); }", 2, true},
		{"if (!seen[item] && ok) { seen[item] = 1; out.push(item); }", 2, true},
		{"if (!seen[item]) { seen[item] = true; out.push(other); }", 2, false},
		{"if (!seen[item]) { seen[item] = true; }", 2, false},
	}
	for _, testCase := range cases {
		file := parse(t, testCase.source)
		node := findNode(file, ast.IsIfStatement)
		if actual := TraversalLeaf(node, testCase.loops); actual != testCase.leaf {
			t.Errorf("TraversalLeaf(%q, %d) = %v", testCase.source, testCase.loops, actual)
		}
	}
	if TraversalLeaf(findNode(parse(t, "while (x) {}"), ast.IsWhileStatement), 3) {
		t.Error("only an if statement can be a leaf")
	}
}

func TestChecklistContext(t *testing.T) {
	source := `function f(a) {
  return [
    ...(a.x ? ['one'] : []),
    ...(a.y ? ['two'] : []),
    ...(a.z && a.w ? ['three'] : []),
  ];
}`
	file := parse(t, source)
	body := findNode(file, ast.IsBlock)
	message, ok := ChecklistContext(body, 4, 3)
	if !ok || message != "Most decisions select optional literal messages using simple field checks in a flat checklist." {
		t.Errorf("checklist = %q, %v", message, ok)
	}
	if _, ok := ChecklistContext(body, 9, 3); ok {
		t.Error("a score the simple reads do not cover stays")
	}
	if _, ok := ChecklistContext(body, 4, 9); ok {
		t.Error("below the threshold stays")
	}
	switchSource := `function g(kind) {
  switch (kind) {
    case 'a': return [...(x.p ? ['one'] : [])];
    case 'b': return [...(x.q ? ['two'] : [])];
  }
}`
	switchBody := findNode(parse(t, switchSource), ast.IsBlock)
	if _, ok := ChecklistContext(switchBody, 2, 2); !ok {
		t.Error("a switch of checklists counts")
	}
	if _, ok := ChecklistContext(findNode(parse(t, "function h() { a(); b(); }"), ast.IsBlock), 2, 2); ok {
		t.Error("only a single statement body counts")
	}
}

func TestStaticRouteAndPermissionFlags(t *testing.T) {
	file := parse(t, "const r = [{ to: '/a', label: 'A' }, { to: '/b', label: t('B', 'c') }, { to: 'b', label: 'x' }, { to: '/c', label: t(k) }, { to: '/d' }];")
	rows := findNode(file, ast.IsArrayLiteralExpression).Elements()
	expected := []string{"literal", "translated", "", "", ""}
	for index, row := range rows {
		if actual := staticRoute(row, "t"); actual != expected[index] {
			t.Errorf("staticRoute(row %d) = %q, want %q", index, actual, expected[index])
		}
	}
	flags := parse(t, "x = canA && canB && (canC);")
	dependencies := map[string]bool{"canA": true, "canB": true, "canC": true}
	whole := findNode(flags, func(node *ast.Node) bool {
		return ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken
	})
	if !permissionFlags(whole, dependencies, func(string) bool { return false }) {
		t.Error("permission flags joined with && are accepted")
	}
	if permissionFlags(whole, dependencies, func(name string) bool { return name == "canB" }) {
		t.Error("a function is not a flag")
	}
	if permissionFlags(whole, map[string]bool{"canA": true}, func(string) bool { return false }) {
		t.Error("a name outside the dependencies is not a flag")
	}
}

func TestCollectEdgesEmptyForDeclarationFile(t *testing.T) {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/project/a.d.ts", Path: "/project/a.d.ts"}, "import './b';", core.ScriptKindTS)
	edges := CollectEdges(file, "a.d.ts", func(string, string, *ast.Node, func(model.UnscannedLocation)) (string, bool) {
		return "b.ts", true
	}, nil)
	if edges == nil || len(edges) != 0 {
		t.Errorf("a declaration file has no edges: %v", edges)
	}
}

func TestTypeOnlyCycleEdgesFollowEmit(t *testing.T) {
	resolve := func(specifier, _ string, _ *ast.Node, _ func(model.UnscannedLocation)) (string, bool) {
		target, known := map[string]string{"./a": "a.ts", "./b": "b.ts"}[specifier]
		return target, known
	}
	second := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/project/b.ts", Path: "/project/b.ts"},
		"import './a'; export interface Options {} export const run = () => {};", core.ScriptKindTS)
	// With verbatimModuleSyntax, removing inline type specifiers leaves an
	// empty import or re-export that still loads the referenced module.
	for _, test := range []struct {
		source           string
		normal, verbatim bool
	}{
		{"import type { Options } from './b';", false, false},
		{"export type { Options } from './b';", false, false},
		{"import { type Options } from './b';", false, true},
		{"export { type Options } from './b';", false, true},
		{"import { type Options } from './b'; export { type Options } from './b';", false, true},
		{"import './b';", true, true},
		{"import {} from './b';", false, true},
		{"import { type Options, run } from './b'; run();", true, true},
		{"export { type Options, run } from './b';", true, true},
	} {
		first := parse(t, test.source)
		for _, verbatim := range []bool{false, true} {
			options := &core.CompilerOptions{}
			want := test.normal
			if verbatim {
				options.VerbatimModuleSyntax = core.TSTrue
				want = test.verbatim
			}
			findings := AnalyzeArchitecture(ArchitectureInput{
				Files: []ArchitectureFile{
					{File: "a.ts", SourceFile: first, CompilerOptions: options},
					{File: "b.ts", SourceFile: second, CompilerOptions: options},
				},
				Resolve: resolve,
			})
			got := len(findings) == 1 && findings[0].RuleID() == "dependency-cycle"
			if got != want || (!want && len(findings) != 0) {
				t.Errorf("%s (verbatim=%v): want cycle %v, got %v", test.source, verbatim, want, findings)
			}
		}
	}
}

func TestPreservesImportDeclarations(t *testing.T) {
	options := &core.CompilerOptions{VerbatimModuleSyntax: core.TSTrue}
	typescript := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/p/a.ts", Path: "/p/a.ts"}, "", core.ScriptKindTS)
	module := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/p/a.MJS", Path: "/p/a.MJS"}, "", core.ScriptKindJS)
	if !PreservesImportDeclarations(typescript, options) || PreservesImportDeclarations(typescript, &core.CompilerOptions{}) || !PreservesImportDeclarations(module, &core.CompilerOptions{}) {
		t.Error("PreservesImportDeclarations")
	}
}

func TestIsBindingScopeKinds(t *testing.T) {
	file := parse(t, "function f(p) { const c = 1; var v = 2; try {} catch (e) {} for (let i = 0;;) {} }")
	scopes := map[string]ast.Kind{}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsIdentifier(node) && IntroducesBinding(node) {
			scopes[node.Text()] = BindingScope(node).Kind
		}
	})
	expected := map[string]ast.Kind{
		"f": ast.KindSourceFile, "p": ast.KindFunctionDeclaration, "c": ast.KindBlock, "v": ast.KindFunctionDeclaration,
		"e": ast.KindCatchClause, "i": ast.KindForStatement,
	}
	if !reflect.DeepEqual(scopes, expected) {
		t.Errorf("scopes = %v", scopes)
	}
}
