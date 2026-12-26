package architecture

// These tests compare the Go port with the output of lib/maintainability compiled by the repository (dist/lib) on the
// sources in testdata/node_parity. The *_expected files are what Node printed for the *_cases files; regenerate them
// with a script that calls the same functions when the TypeScript changes.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const nodeParityDirectory = "testdata/node_parity/"

func readParityFile(t *testing.T, name string) []byte {
	t.Helper()
	raw, err := os.ReadFile(nodeParityDirectory + name)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))
}

func parseCase(file string, source string) *ast.SourceFile {
	name := "/proj/" + file
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: tspath.Path(name)}, source, core.GetScriptKindFromFileName(file))
}

func compareLines(t *testing.T, expectedFile string, actual []string) {
	t.Helper()
	expected := strings.Split(strings.TrimRight(string(readParityFile(t, expectedFile)), "\n"), "\n")
	for index := 0; index < len(expected) || index < len(actual); index++ {
		var want, got string
		if index < len(expected) {
			want = expected[index]
		}
		if index < len(actual) {
			got = actual[index]
		}
		if want != got {
			t.Errorf("%s line %d\n got: %s\nwant: %s", expectedFile, index+1, got, want)
			return
		}
	}
}

func quoteJSON(value any) string {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
	return strings.TrimRight(buffer.String(), "\n")
}

func tagOf(caseName string, file *ast.SourceFile, node *ast.Node) string {
	line, character := tsx.ECMALineAndCharacter(file, tsx.Start(file, node))
	return fmt.Sprintf("%s %d:%d %s", caseName, line+1, character+1, strings.TrimPrefix(node.Kind.String(), "Kind"))
}

func TestCollectEdgesMatchesNode(t *testing.T) {
	var cases []struct {
		Name    string
		File    string
		Source  string
		Options map[string]any
	}
	if err := json.Unmarshal(readParityFile(t, "edges_cases.json"), &cases); err != nil {
		t.Fatal(err)
	}
	var expected map[string]struct {
		Edges []struct {
			To             string
			Line, Column   int
			Kind           string
			ConstEnumNames []string
			NestForwardRef bool
		}
		Enums []string
	}
	if err := json.Unmarshal(readParityFile(t, "edges_expected.json"), &expected); err != nil {
		t.Fatal(err)
	}
	resolve := func(specifier string, _ string, _ *ast.Node, _ func(model.UnscannedLocation)) (string, bool) {
		if strings.HasPrefix(specifier, ".") {
			return "r/" + strings.TrimPrefix(specifier, "./"), true
		}
		return "", false
	}
	for _, testCase := range cases {
		options := &core.CompilerOptions{}
		for key, value := range testCase.Options {
			switch key {
			case "isolatedModules":
				options.IsolatedModules = core.TSTrue
			case "emitDecoratorMetadata":
				options.EmitDecoratorMetadata = core.TSTrue
			case "experimentalDecorators":
				options.ExperimentalDecorators = core.TSTrue
			case "verbatimModuleSyntax":
				options.VerbatimModuleSyntax = core.TSTrue
			case "jsx":
				options.Jsx = core.JsxEmit(int(value.(float64)))
			}
		}
		file := parseCase(testCase.File, testCase.Source)
		var got, want []string
		for _, edge := range CollectEdges(file, testCase.File, resolve, options) {
			got = append(got, fmt.Sprintf("%s %d:%d %s %v %v", edge.To, edge.Line, edge.Column, edge.Kind, edge.ConstEnumNames, edge.NestForwardRef))
		}
		for _, edge := range expected[testCase.Name].Edges {
			want = append(want, fmt.Sprintf("%s %d:%d %s %v %v", edge.To, edge.Line, edge.Column, edge.Kind, edge.ConstEnumNames, edge.NestForwardRef))
		}
		if strings.Join(got, "\n") != strings.Join(want, "\n") {
			t.Errorf("%s edges\n got: %s\nwant: %s", testCase.Name, strings.Join(got, " | "), strings.Join(want, " | "))
		}
		if fmt.Sprint(ExportedConstEnums(file)) != fmt.Sprint(append([]string{}, expected[testCase.Name].Enums...)) {
			t.Errorf("%s const enums got %v want %v", testCase.Name, ExportedConstEnums(file), expected[testCase.Name].Enums)
		}
	}
}

func renderLoad(load FileMatchLoadResult) string {
	switch {
	case load.Unresolvable:
		return `"unresolvable"`
	case load.Unmatched != nil:
		return fmt.Sprintf(`{"kind":"unmatched","directory":%s,"pattern":%s}`, quoteJSON(load.Unmatched.Directory), quoteJSON(load.Unmatched.Pattern))
	case load.FileMatch != nil:
		match := load.FileMatch
		if match.Kind == model.FileMatchKindGlob {
			return fmt.Sprintf(`{"kind":"glob","include":%s,"exclude":%s}`, quoteJSON(match.Include), quoteJSON(match.Exclude))
		}
		text := fmt.Sprintf(`{"kind":"context","directory":%s,"recursive":%v`, quoteJSON(match.Directory), match.Recursive)
		if match.AnyDepth {
			text += `,"anyDepth":true`
		}
		if match.Source != nil {
			text += `,"source":` + quoteJSON(*match.Source) + `,"flags":` + quoteJSON(*match.Flags)
		}
		return text + "}"
	}
	return "null"
}

func nodeTextOrUndefined(file *ast.SourceFile, node *ast.Node) string {
	if node == nil {
		return "undefined"
	}
	return tsx.Text(file, node)
}

func TestModuleUsageHelpersMatchNode(t *testing.T) {
	var cases []struct{ Name, File, Source string }
	if err := json.Unmarshal(readParityFile(t, "dynamic_cases.json"), &cases); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, testCase := range cases {
		file := parseCase(testCase.File, testCase.Source)
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			tag := tagOf(testCase.Name, file, node)
			if ast.IsCallExpression(node) {
				lines = append(lines, tag+" fileMatchLoad "+renderLoad(FileMatchLoad(node, testCase.File, nil)))
				lines = append(lines, tag+" metaUrlLoad "+nodeTextOrUndefined(file, MetaUrlLoad(node)))
				if arguments := tsx.Arguments(node); len(arguments) > 0 {
					lines = append(lines, tag+" head "+quoteJSON(SpecifierHead(arguments[0])))
					lines = append(lines, tag+fmt.Sprintf(" tmp %v", StartsInTemporaryDirectory(arguments[0])))
					lines = append(lines, tag+fmt.Sprintf(" numeric %v", NumericConstant(arguments[0])))
					lines = append(lines, tag+" resolved "+nodeTextOrUndefined(file, ResolvedPath(arguments[0])))
				}
			}
			if ast.IsNewExpression(node) {
				if module := ModuleUsageDynamicUrlModule(node); module != nil {
					var literals []string
					for _, literal := range module.Literals {
						literals = append(literals, nodeTextOrUndefined(file, literal))
					}
					lines = append(lines, tag+" urlModule "+strings.Join(literals, ","))
				} else {
					lines = append(lines, tag+" urlModule undefined")
				}
				if worker := NodeWorkerModule(node); worker != nil {
					lines = append(lines, tag+" worker "+worker.Specifier+" "+nodeTextOrUndefined(file, worker.Literal))
				} else {
					lines = append(lines, tag+" worker undefined")
				}
			}
			if ast.IsIdentifier(node) && (node.Text() == "require" || node.Text() == "URL") {
				lines = append(lines, tag+fmt.Sprintf(" shadowed %v", IsLoaderShadowed(node)))
			}
			tsx.ForEachChild(node, visit)
		}
		visit(file.AsNode())
	}
	compareLines(t, "dynamic_expected.txt", lines)
}

func TestChecklistAndTraversalMatchNode(t *testing.T) {
	var cases []struct{ Name, File, Source string }
	if err := json.Unmarshal(readParityFile(t, "checklist_cases.json"), &cases); err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, testCase := range cases {
		file := parseCase(testCase.File, testCase.Source)
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			tag := tagOf(testCase.Name, file, node)
			if ast.IsIfStatement(node) {
				lines = append(lines, tag+fmt.Sprintf(" leaf %v", TraversalLeaf(node, 2)))
				lines = append(lines, tag+fmt.Sprintf(" leaf1 %v", TraversalLeaf(node, 1)))
			}
			if ast.IsFunctionLike(node) && node.Body() != nil {
				for _, pair := range [][2]int{{3, 2}, {4, 3}, {6, 3}, {2, 2}, {9, 5}} {
					reason, ok := ChecklistContext(node.Body(), pair[0], pair[1])
					if !ok {
						reason = "undefined"
					}
					lines = append(lines, tag+fmt.Sprintf(" checklist %d,%d ", pair[0], pair[1])+reason)
				}
				elements := 0
				if ast.IsArrayLiteralExpression(node.Body()) {
					elements = len(node.Body().Elements()) + 1
				}
				for _, score := range []int{elements, elements + 1} {
					reason, ok := RouteTableContext(node.Body(), score)
					if !ok {
						reason = "undefined"
					}
					lines = append(lines, tag+fmt.Sprintf(" route %d ", score)+reason)
				}
			}
			tsx.ForEachChild(node, visit)
		}
		visit(file.AsNode())
	}
	compareLines(t, "checklist_expected.txt", lines)
}

func TestToolingConsoleContextMatchesNode(t *testing.T) {
	root, err := filepath.Abs(nodeParityDirectory + "tooling_project")
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	for _, relative := range []string{"scripts/tool.ts", "scripts/tool2.ts", "scripts/tool3.js", "src/plugin.ts"} {
		file := filepath.Join(root, filepath.FromSlash(relative))
		raw, readError := os.ReadFile(file)
		if readError != nil {
			t.Fatal(readError)
		}
		normalized := tspath.NormalizePath(file)
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: normalized, Path: tspath.Path(normalized)}, string(raw), core.GetScriptKindFromFileName(file))
		context := ToolingConsoleContext(osvfs.FS(), source)
		tsx.ForEachDescendant(source.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) && tsx.Text(source, node.Expression().Expression()) == "console" {
				line, character := tsx.ECMALineAndCharacter(source, tsx.Start(source, node))
				lines = append(lines, fmt.Sprintf("%s %d:%d %v", relative, line+1, character+1, context(node)))
			}
		})
		lines = append(lines, fmt.Sprintf("%s excluded %v", relative, IsExcludedSource(file, source)))
	}
	for _, name := range []string{"/a/__generated__/x.ts", "/a/b.generated.ts", "/a/c.d.ts", "/a/vendor/x.ts", "/a/x.min.js", "/a/ok.ts", `C:\a\gen\x.ts`, "/a/examples/x.ts"} {
		normalized := tspath.NormalizePath(name)
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: normalized, Path: tspath.Path(normalized)}, "export const a = 1;", core.ScriptKindTS)
		lines = append(lines, fmt.Sprintf("%s excluded %v", name, IsExcludedSource(name, source)))
	}
	compareLines(t, "tooling_expected.txt", lines)
}

func TestCliOnlyReachableHelperMatchesNode(t *testing.T) {
	root, err := filepath.Abs(nodeParityDirectory + "reachability_project")
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	walkError := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkError error) error {
		if walkError != nil || entry.IsDir() || (!strings.HasSuffix(path, ".ts") && !strings.HasSuffix(path, ".js")) {
			return walkError
		}
		relative, _ := filepath.Rel(root, path)
		relative = filepath.ToSlash(relative)
		normalized := tspath.NormalizePath(path)
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: normalized, Path: tspath.Path(normalized)}, "", core.GetScriptKindFromFileName(path))
		lines = append(lines, fmt.Sprintf("%s %v", relative, IsCliOnlyReachableHelper(osvfs.FS(), source, relative, nil)))
		return nil
	})
	if walkError != nil {
		t.Fatal(walkError)
	}
	sort.Strings(lines)
	compareLines(t, "reachability_expected.txt", lines)
}

func TestTsconfigAliasPathsMatchNode(t *testing.T) {
	paths := collections.NewOrderedMapFromList([]collections.MapEntry[string, []string]{
		{Key: "@modules/*", Value: []string{"./src/modules/*"}}, {Key: "@/*", Value: []string{"src/*"}}, {Key: "exact", Value: []string{"src/exact.ts"}},
		{Key: "multi/*", Value: []string{"a/*", "b/*"}}, {Key: "two/*/*", Value: []string{"x/*"}}, {Key: "@out/*", Value: []string{"../outside/*"}},
		{Key: "@abs/*", Value: []string{"/abs/*"}}, {Key: "@lib/*", Value: []string{"src/lib/*"}}, {Key: "@lib/deep/*", Value: []string{"src/deep/*"}},
		{Key: "sfx/*.js", Value: []string{"src/sfx/*.ts"}}, {Key: "*", Value: []string{"x/*"}}, {Key: "#a", Value: []string{"src/a/index.ts"}}, {Key: "é/*", Value: []string{"src/e/*"}},
	})
	render := func(values []string, ok bool) string {
		if !ok {
			return "null"
		}
		return quoteJSON(values)
	}
	optionsReturning := func(options *core.CompilerOptions) model.ModuleResolver {
		return model.ModuleResolver{OptionsFor: func(string) *core.CompilerOptions { return options }}
	}
	var lines []string
	alias := TsconfigAliasPaths(optionsReturning(&core.CompilerOptions{Paths: paths, BaseUrl: "/proj"}), "/proj/src/a/b.ts", "src/a/b.ts")
	for _, specifier := range []string{"@modules/x.ts", "@/lib/y", "exact", "multi/z", "two/a/b", "@out/q", "@abs/q", "nomatch", "other/z", "@modules/", "@/", "@lib/deep/q", "@lib/q", "sfx/a.js", "sfx/a.ts", "#a", "é/ü", "*", "exact*"} {
		values, ok := alias(specifier)
		lines = append(lines, specifier+" "+render(values, ok))
	}
	alias = TsconfigAliasPaths(optionsReturning(&core.CompilerOptions{Paths: paths, PathsBasePath: "/proj/sub"}), "/proj/sub/src/a/b.ts", "src/a/b.ts")
	for _, specifier := range []string{"@/lib/y", "@out/q"} {
		values, ok := alias(specifier)
		lines = append(lines, "pb "+specifier+" "+render(values, ok))
	}
	undefinedOrFunc := func(alias AliasPaths) string {
		if alias == nil {
			return "undefined"
		}
		return "func"
	}
	lines = append(lines, "nopaths "+undefinedOrFunc(TsconfigAliasPaths(optionsReturning(&core.CompilerOptions{BaseUrl: "/proj"}), "/proj/a.ts", "a.ts")))
	lines = append(lines, "nobase "+undefinedOrFunc(TsconfigAliasPaths(optionsReturning(&core.CompilerOptions{Paths: paths}), "/proj/a.ts", "a.ts")))
	compareLines(t, "alias_expected.txt", lines)
}
