package quality

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func parseTypeScript(source string, fileName string) *ast.SourceFile {
	absoluteName := fileName
	if !strings.HasPrefix(absoluteName, "/") {
		absoluteName = "/" + absoluteName
	}
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: absoluteName, Path: tspath.Path(absoluteName)}, source, core.ScriptKindTS)
}

func TestLinesOfCodeSkipsCommentsAndBlankLines(t *testing.T) {
	source := "// header\n\nconst a = 1;\n/* block\n comment */\nfunction f() {\n\n}\n"
	file := parseTypeScript(source, "lines.ts")
	// Lines holding a token: `const a = 1;`, `function f() {` and `}`.
	if got := linesOfCode(file, file.AsNode()); got != 3 {
		t.Errorf("linesOfCode = %d, want 3", got)
	}
}

func TestLinesOfCodeCountsEveryLineOfATemplateLiteral(t *testing.T) {
	file := parseTypeScript("const text = `one\n\ntwo`;\n", "template.ts")
	if got := linesOfCode(file, file.AsNode()); got != 3 {
		t.Errorf("linesOfCode = %d, want 3", got)
	}
}

func TestCheckSizeLimitsLongParameterList(t *testing.T) {
	source := "export function many(a: number, b: number, c: number, d: number, e: number, f: number) { return a; }\n" +
		"export function few(a: number) { return a; }\n"
	file := parseTypeScript(source, "/project/src/many.ts")
	fileSystem := vfstest.FromMap(map[string]any{"/project/package.json": "{}"}, true)
	findings := CheckSizeLimits(fileSystem, file, "src/many.ts", nil, nil)
	if len(findings) != 1 {
		t.Fatalf("got %d findings, want 1", len(findings))
	}
	finding := findings[0]
	if finding.RuleID() != "long-parameter-list" || finding.Line() != 1 {
		t.Errorf("unexpected finding %v:%d", finding.RuleID(), finding.Line())
	}
}

func TestCheckSizeLimitsLargeModuleKeyOrderPutsReasonBeforeMessage(t *testing.T) {
	lines := make([]string, 0, 12)
	for index := 0; index < 12; index++ {
		lines = append(lines, "export const value"+strings.Repeat("x", index)+" = 1;")
	}
	file := parseTypeScript(strings.Join(lines, "\n"), "/project/src/big.ts")
	fileSystem := vfstest.FromMap(map[string]any{"/project/package.json": "{}"}, true)
	limits := model.AnalysisLimits{SizeLimits: model.SizeLimits{LargeModuleLines: 5, LargeClassMembers: 30, LongParameterCount: 5}}
	findings := CheckSizeLimits(fileSystem, file, "src/big.ts", &limits, nil)
	if len(findings) != 1 || findings[0].RuleID() != "large-module" {
		t.Fatalf("unexpected findings %v", findings)
	}
	if !strings.HasPrefix(findings[0].String("message"), "This module has 12 lines of code (limit 5, ") {
		t.Errorf("unexpected message %q", findings[0].String("message"))
	}
}

func TestSuppressionReason(t *testing.T) {
	cases := []struct {
		comment   string
		directive string
		hasReason bool
		matched   bool
	}{
		{"// @ts-ignore", "ignore", false, true},
		{"// @ts-ignore -", "ignore", false, true},
		{"// @ts-expect-error: the vendor type is wrong", "expect-error", true, true},
		{"/// @ts-nocheck", "nocheck", false, true},
		{"/* explains why\n * @ts-ignore */", "ignore", true, true},
		{"/* @ts-ignore */", "ignore", false, true},
		{"// not a directive", "", false, false},
		{"// see @ts-ignore", "", false, false},
	}
	for _, testCase := range cases {
		directive, hasReason, matched := suppressionReason(testCase.comment)
		if directive != testCase.directive || hasReason != testCase.hasReason || matched != testCase.matched {
			t.Errorf("suppressionReason(%q) = %q %v %v, want %q %v %v", testCase.comment, directive, hasReason, matched,
				testCase.directive, testCase.hasReason, testCase.matched)
		}
	}
}

func objectLiteralProperties(t *testing.T, source string) []*ast.Node {
	file := parseTypeScript("const options = "+source+";\n", "options.ts")
	declaration := file.Statements.Nodes[0].AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0]
	return declaration.Initializer().Properties()
}

func TestReadOnlyOption(t *testing.T) {
	cases := []struct {
		source  string
		value   bool
		defined bool
	}{
		{"{ only: true }", true, true},
		{"{ only: false }", false, true},
		{"{ skip: true }", false, false},
		{"{ only: true, ...other }", false, true},
		{"{ only: true, ...{ only: false } }", false, true},
		{"{ ['only']: true }", true, true},
		{"{ only: true, [key]: true }", false, true},
		{"{ [key]: true, only: true }", true, true},
	}
	for _, testCase := range cases {
		value, defined := readOnlyOption(objectLiteralProperties(t, testCase.source))
		if value != testCase.value || defined != testCase.defined {
			t.Errorf("readOnlyOption(%s) = %v %v, want %v %v", testCase.source, value, defined, testCase.value, testCase.defined)
		}
	}
}

func TestDirectOnlyOptionIgnoresAccessorWithoutThis(t *testing.T) {
	value, _ := readDirectOnlyOption(objectLiteralProperties(t, "{ only: true, get other() { return 1; } }"))
	if !value {
		t.Error("a getter that never reaches the object cannot change `only`")
	}
	value, _ = readDirectOnlyOption(objectLiteralProperties(t, "{ get only() { return true; }, get other() { return this.only; } }"))
	if value {
		t.Error("a getter that reads `this` can change `only`")
	}
}

func TestArrayIndexKeys(t *testing.T) {
	for key, want := range map[string]bool{"0": true, "7": true, "4294967294": true, "4294967295": false, "01": false, "a": false, "-1": false} {
		if got := isArrayIndex(key); got != want {
			t.Errorf("isArrayIndex(%q) = %v, want %v", key, got, want)
		}
	}
}

func TestDevPolarity(t *testing.T) {
	cases := []struct {
		condition string
		want      devPolarity
	}{
		{"__DEV__", devWhenTruePolarity},
		{"!__DEV__", devWhenFalsePolarity},
		{"process.env.NODE_ENV !== 'production'", devWhenTruePolarity},
		{"process.env.NODE_ENV === \"production\"", devWhenFalsePolarity},
		{"import.meta.env.PROD", devWhenFalsePolarity},
		{"__DEV__ && enabled", devWhenTruePolarity},
		{"import.meta.env.PROD || enabled", devWhenFalsePolarity},
		{"DEBUG", devWhenTruePolarity},
		{"other", ""},
	}
	for _, testCase := range cases {
		source := "const DEBUG = false;\nif (" + testCase.condition + ") {}\n"
		file := parseTypeScript(source, "polarity.ts")
		condition := file.Statements.Nodes[1].Expression()
		if got := devPolarityOf(hoistedBindingCache{}, condition, file); got != testCase.want {
			t.Errorf("devPolarityOf(%s) = %q, want %q", testCase.condition, got, testCase.want)
		}
	}
}

func TestStrayConsolePrefilterPreservesServerFindings(test *testing.T) {
	const name = "src/service.ts"
	const path = "/repo/" + name
	for _, sample := range []struct {
		text string
		want int
	}{
		{"console.log('café');", 1},
		{"console /* gap */ .log('skipped by original literal check');", 0},
		{"const note = 'console.log';", 0},
		{"const π = 3;", 0},
		{"function show(console) { console.log('local'); }", 0},
	} {
		text := "import 'node:http';\nexport function send() { " + sample.text + " }"
		files := vfstest.FromMap(map[string]string{"/repo/package.json": "{}", path: text}, true)
		source := parseTypeScript(text, path)
		got := CheckStrayConsole(files, source, name, &core.CompilerOptions{}, nil, nil)
		if len(got) != sample.want {
			test.Errorf("got %d console findings for %q, want %d", len(got), sample.text, sample.want)
		}
	}
}

func TestConsoleMethodRespectsLocalBinding(t *testing.T) {
	file := parseTypeScript("console.log(1);\nfunction f(console) { console.log(2); }\nfunction g() { var console = x; console.info(3); }\n", "console.ts")
	var calls []*ast.Node
	var collect func(node *ast.Node)
	collect = func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			calls = append(calls, node)
		}
		node.ForEachChild(func(child *ast.Node) bool {
			collect(child)
			return false
		})
	}
	collect(file.AsNode())
	got := []bool{}
	for _, call := range calls {
		_, ok := ConsoleMethodOf(call)
		got = append(got, ok)
	}
	if len(got) != 3 || !got[0] || got[1] || got[2] {
		t.Errorf("console methods found = %v, want [true false false]", got)
	}
}

func TestLoggerReplacement(t *testing.T) {
	file := parseTypeScript("import { logger } from './logger';\nfunction run() { console.log('a'); console.trace('b'); }\n", "replace.ts")
	var calls []*ast.Node
	var collect func(node *ast.Node)
	collect = func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			calls = append(calls, node)
		}
		node.ForEachChild(func(child *ast.Node) bool {
			collect(child)
			return false
		})
	}
	collect(file.AsNode())
	if replacement := LoggerReplacementOf(file, calls[0]); replacement == nil || replacement.Replacement != "logger.info" {
		t.Errorf("console.log replacement = %v", replacement)
	}
	if replacement := LoggerReplacementOf(file, calls[1]); replacement != nil {
		t.Errorf("console.trace has no logger level, got %v", replacement)
	}
}

func TestTypeEscapeHatches(t *testing.T) {
	source := strings.Join([]string{
		"export function load(input: any): Function { return input; }",
		"function inner(value: Object) { return value; }",
		"export type Props = {};",
		"export const handler = (event: any) => event;",
		"try { run(); } catch (error: any) { report(error); }",
		"",
	}, "\n")
	file := parseTypeScript(source, "/project/src/hatches.ts")
	fileSystem := vfstest.FromMap(map[string]any{"/project/package.json": "{}"}, true)
	findings := CheckTypeEscapeHatches(fileSystem, file, "src/hatches.ts")
	type summary struct {
		rule   string
		line   int
		reason string
	}
	got := []summary{}
	for _, finding := range findings {
		got = append(got, summary{finding.RuleID(), finding.Line(), finding.String("contextualReason")})
	}
	want := []summary{
		{"explicit-any", 1, ""},
		{"unsafe-wide-type", 1, ""},
		{"unsafe-wide-type", 2, localReason},
		{"explicit-any", 4, ""},
		{"explicit-any", 5, localReason},
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for index := range want {
		if got[index] != want[index] {
			t.Errorf("finding %d = %v, want %v", index, got[index], want[index])
		}
	}
}

func TestDoubleTypeAssertionAndSuppressionAndFocusedTest(t *testing.T) {
	source := strings.Join([]string{
		"// @ts-ignore",
		"const a = value as unknown as Row;",
		"// @ts-expect-error: wrong on purpose",
		"const b = 1;",
		"",
	}, "\n")
	file := parseTypeScript(source, "/project/src/casts.ts")
	fileSystem := vfstest.FromMap(map[string]any{"/project/package.json": "{}"}, true)
	findings := CheckTypeSafetyHygieneWithChecker(fileSystem, file, "src/casts.ts", nil)
	got := []string{}
	for _, finding := range findings {
		got = append(got, finding.RuleID()+":"+jskit.NumberToString(float64(finding.Line())))
	}
	want := []string{"ts-suppression-without-reason:1", "double-type-assertion:2"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestFocusedTestOptionsUseIsolatedChecker(t *testing.T) {
	source := `import { test as run } from 'node:test';
run("focused", { only: true }, () => {});
function local(run: Function) {
 run("shadowed", { only: true }, () => {});
}`
	file := parseTypeScript(source, "/project/src/example.test.ts")
	fileSystem := vfstest.FromMap(map[string]any{"/project/package.json": "{}"}, true)
	findings := CheckTypeSafetyHygiene(fileSystem, file, "src/example.test.ts")
	if len(findings) != 1 || findings[0].RuleID() != "focused-test-committed" || findings[0].Line() != 2 {
		t.Fatalf("expected only the imported runner call on line 2 to be focused, got %v", findings)
	}
}

func TestConfiguredLimitsFallsBackToLegacy(t *testing.T) {
	filename := "/project/loadwise.config.json"
	settings := &model.LoadwiseSettings{
		Filename: &filename,
		RuleOptions: func(ruleID string, relativeFile string) model.RuleOptions {
			if ruleID != "large-module" {
				return nil
			}
			options := jskit.NewMap[string, model.RuleOptionValue]()
			options.Set("maxLines", model.RuleOptionValue{Kind: model.RuleOptionKindNumber, Number: 900})
			return options
		},
	}
	legacy := model.SizeLimits{LargeModuleLines: 600, LargeClassMembers: 30, LongParameterCount: 5}
	limits := ConfiguredLimits(settings, "/project", legacy)("src/a.ts")
	if limits.LargeModuleLines != 900 || limits.LargeClassMembers != 30 || limits.LongParameterCount != 5 || limits.MaxClassLines != nil {
		t.Errorf("unexpected limits %+v", limits)
	}
}
