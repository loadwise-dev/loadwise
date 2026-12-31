package filesinjection

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// reportedFinding is one context.report call.
type reportedFinding struct {
	line, column int
	text         string
	reason       string
}

// requestData is the request data the fake taint engine recognises.
var requestData = regexp.MustCompile(`req\.(?:query|body|params)\.\w+`)

// fakeTaint stands in for the taint engine, which another unit owns: an expression carries request data when its
// text, or the text of a const it names or an operand of a template or `+`, reads `req.query.x`, `req.body.x` or
// `req.params.x`; a function parameter has no traced caller (the probe functions are never called).
type fakeTaint struct {
	context *model.SecurityRuleContext
}

func (taint fakeTaint) label(expression *ast.Node) string {
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	switch {
	case ast.IsIdentifier(value):
		if initializer := sharedmisc.ConstInitializer(value, taint.context.Checker); initializer != nil {
			return taint.label(initializer)
		}
		// `const [first] = request.split(...)`: the destructured value comes from the initializer.
		if symbol := taint.context.Checker.GetSymbolAtLocation(value); symbol != nil && symbol.ValueDeclaration != nil && ast.IsBindingElement(symbol.ValueDeclaration) {
			for current := symbol.ValueDeclaration; current != nil; current = current.Parent {
				if ast.IsVariableDeclaration(current) && current.Initializer() != nil {
					return taint.label(current.Initializer())
				}
			}
		}
	case ast.IsTemplateExpression(value):
		for _, span := range value.AsTemplateExpression().TemplateSpans.Nodes {
			if label := taint.label(span.AsTemplateSpan().Expression); label != "" {
				return label
			}
		}
	case ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken:
		if label := taint.label(value.AsBinaryExpression().Left); label != "" {
			return label
		}
		return taint.label(value.AsBinaryExpression().Right)
	}
	return requestData.FindString(taint.context.NodeText(value))
}

func (taint fakeTaint) Trace(expression *ast.Node, sinkKind model.SinkKind, parameterModel *model.TaintParameterModel) *model.Trace {
	if label := taint.label(expression); label != "" {
		return &model.Trace{Label: label, SourceNode: expression}
	}
	return nil
}

func (taint fakeTaint) IsUntracedParameter(expression *ast.Node) bool {
	if !ast.IsIdentifier(expression) {
		return false
	}
	symbol := taint.context.Checker.GetSymbolAtLocation(expression)
	return symbol != nil && len(symbol.Declarations) > 0 && ast.IsParameterDeclaration(symbol.Declarations[0])
}

func (taint fakeTaint) UrlControl(expression *ast.Node) *model.UrlControl { return nil }

// securityContext builds a program with the bundled lib files, as a scan has, and a context whose reports are
// recorded in reports.
func securityContext(test *testing.T, source string, reports *[]reportedFinding) *model.SecurityRuleContext {
	test.Helper()
	const path = "/repo/a.ts"
	fileSystem := bundled.WrapFS(vfstest.FromMap(map[string]string{path: source}, true))
	host := compiler.NewCompilerHost("/repo", fileSystem, bundled.LibPath(), nil, nil)
	options := tsoptions.NewParsedCommandLine(&core.CompilerOptions{Strict: core.TSFalse}, []string{path}, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: options, Host: host, SingleThreaded: core.TSTrue})
	typeChecker, release := program.GetTypeChecker(test.Context())
	test.Cleanup(release)
	file := program.GetSourceFile(path)
	tracked := &rule.Program{TS: program, Checker: typeChecker}
	test.Cleanup(tracked.Track())
	context := &rule.Context{File: file, Text: source, Checker: typeChecker, Program: tracked}
	context.Reporter = func(context *rule.Context, reported rule.Report) {
		node, ruleID, message, contextualReason := reported.Node, reported.RuleID, reported.Message, reported.ContextualReason
		line, column := context.LineAndColumn(context.Start(node))
		*reports = append(*reports, reportedFinding{line, column, ruleID + ": " + message, contextualReason})
	}
	security := &model.SecurityRuleContext{Context: context}
	security.Taint = fakeTaint{context: security}
	libraryCalls := map[*ast.Node]*model.LibraryCall{}
	security.LibraryCall = func(call *ast.Node) *model.LibraryCall {
		found, known := libraryCalls[call]
		if !known {
			found = securitybindings.LibraryCall(call, context)
			libraryCalls[call] = found
		}
		return found
	}
	return security
}

// sortedLines orders reports by position, as the scan sorts the findings of a file.
func sortedLines(reports []reportedFinding) []string {
	slices.SortStableFunc(reports, func(left, right reportedFinding) int {
		if left.line != right.line {
			return left.line - right.line
		}
		return left.column - right.column
	})
	lines := make([]string, len(reports))
	for index, report := range reports {
		lines[index] = fmt.Sprintf("%d:%d:%s", report.line, report.column, report.text)
		if report.reason != "" {
			lines[index] += " [" + report.reason + "]"
		}
	}
	return lines
}

// runChecks runs the injection checks on every node, in a fixed order.
func runChecks(context *model.SecurityRuleContext) {
	tsx.ForEachDescendant(context.File.AsNode(), func(node *ast.Node) {
		switch {
		case ast.IsCallExpression(node):
			for _, check := range []model.SecurityCheck{LdapCheck, CommandCheck, CommandCheckExecutable, CheckCode, CheckDeserialization, CheckTemplate, CheckEscapeReplace} {
				check(node, context)
			}
		case ast.IsNewExpression(node):
			CheckCode(node, context)
		case ast.IsTaggedTemplateExpression(node):
			CommandTemplateCheckTemplate(node, context)
		}
	})
}

func TestBackslashLiteralSpellings(t *testing.T) {
	const source = `/\x5c/g; /\u005C/g; /\u{5c}/gu; /\u{005C}/gv; /\u{5c}/g; /\x5d/g; /[^\x5c]/g;`
	var reports []reportedFinding
	context := securityContext(t, source, &reports)
	for index, expected := range []bool{true, true, true, true, false, false, false} {
		expression := context.File.Statements.Nodes[index].Expression()
		if matchesBackslash(expression, context) != expected {
			t.Errorf("incorrect backslash classification for %s", expression.Text())
		}
	}
}

func TestShellSettingRequiresLocalWrite(t *testing.T) {
	const source = `const options = {};
function unrelated() { options.shell = true; }
inspect(options);
options.shell = true;
inspect(options);
register(() => inspect(options));`
	var reports []reportedFinding
	context := securityContext(t, source, &reports)
	for index, expected := range map[int]bool{2: false, 4: true} {
		call := context.File.Statements.Nodes[index].Expression()
		if shellEnabled(tsx.Arguments(call)[0], context) != expected {
			t.Errorf("unexpected shell setting at statement %d", index)
		}
	}
	handler := tsx.Arguments(context.File.Statements.Nodes[5].Expression())[0]
	if !shellEnabled(tsx.Arguments(handler.Body())[0], context) {
		t.Error("a module-level write runs before a later handler")
	}
}

// TestRulesMatchJavaScript compares every report with what `loadwise sec --json --all-findings` printed for the same
// source (testdata/<name>.expected.txt, produced by the JavaScript engine). The probes `cmd`, `code` and `tpl` need
// request data, which the fake taint engine recognises by its text.
func TestRulesMatchJavaScript(test *testing.T) {
	for _, name := range []string{"escape", "escape2", "cmd", "code", "tpl", "more"} {
		test.Run(name, func(test *testing.T) {
			source, err := os.ReadFile("testdata/" + name + ".ts")
			if err != nil {
				test.Fatal(err)
			}
			expected, err := os.ReadFile("testdata/" + name + ".expected.txt")
			if err != nil {
				test.Fatal(err)
			}
			var reports []reportedFinding
			runChecks(securityContext(test, string(source), &reports))
			want := strings.Split(strings.TrimRight(string(expected), "\n"), "\n")
			got := sortedLines(reports)
			if !slices.Equal(got, want) {
				for _, line := range got {
					if !slices.Contains(want, line) {
						test.Errorf("unexpected: %.250s", line)
					}
				}
				for _, line := range want {
					if !slices.Contains(got, line) {
						test.Errorf("missing:    %.250s", line)
					}
				}
				test.Fatalf("%d reports, want %d", len(got), len(want))
			}
		})
	}
}
