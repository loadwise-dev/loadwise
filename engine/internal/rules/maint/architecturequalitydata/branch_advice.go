// Go counterpart of lib/maintainability/cli/branch-advice.ts, which stays in Node: the advice texts and the loop-guard
// comparison functions.ts attaches to its findings. The text is built from syntax alone, so the Go side computes it
// rather than receiving it from Node.
// TODO(F-scan-program): Node keeps branch-advice.ts; the two copies must change together.
package architecturequalitydata

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	maximumComparisonLines      = 17
	maximumComparisonCharacters = 1500
)

var (
	lineBreakPattern        = jsre.MustCompile(`\r?\n`, "")
	leadingBlankPattern     = jsre.MustCompile(`^[ \t]*`, "")
	leadingIndentPattern    = jsre.MustCompile(`^[ \t]+`, "")
	backtickOrBackslashLine = jsre.MustCompile("[\x60\\\\]", "")
)

func branchAdviceSourceLines(node *ast.Node, source *ast.SourceFile) string {
	first := tsx.ECMALine(source, tsx.Start(source, node)) + 1
	last := tsx.ECMALine(source, node.End()-1) + 1
	if first == last {
		return "line " + jskit.NumberToString(float64(first))
	}
	return "lines " + jskit.NumberToString(float64(first)) + "–" + jskit.NumberToString(float64(last))
}

// simpleName returns the name text, or ok=false for undefined.
func simpleName(node *ast.Node) (string, bool) {
	if node != nil && ast.IsIdentifier(node) {
		return node.Text(), true
	}
	if node != nil && ast.IsPropertyAccessExpression(node) && ast.IsIdentifier(node.Name()) {
		if ast.IsIdentifier(node.Expression()) {
			return node.Expression().Text() + "." + node.Name().Text(), true
		}
		return node.Name().Text(), true
	}
	return "", false
}

// The main walk has already counted each statement's decisions and excluded nested callbacks.
// sectionAdvice returns the advice text, or ok=false for undefined.
func sectionAdvice(section *ast.Node, source *ast.SourceFile) (string, bool) {
	if section == nil {
		return "", false
	}
	lines := branchAdviceSourceLines(section, source)
	if ast.IsSwitchStatement(section) {
		selectorText := ""
		if selector, found := simpleName(section.Expression()); found && selector != "" {
			selectorText = " on " + selector
		}
		return "Extract one outcome from the switch" + selectorText + " at " + lines + ", preserving fallthrough and default handling.", true
	}
	if ast.IsIterationStatement(section, false) {
		return "Extract the per-iteration work at " + lines + ", keeping iteration order and early exits in the loop.", true
	}
	if ast.IsTryStatement(section) {
		return "Extract the work inside the try at " + branchAdviceSourceLines(section.AsTryStatement().TryBlock, source) +
			". Keep the call inside the try to preserve failure and cleanup behavior.", true
	}
	if ast.IsReturnStatement(section) {
		return "Extract the return calculation at " + lines + " into a named operation that preserves short-circuit evaluation.", true
	}
	if ast.IsIfStatement(section) {
		return "Extract the work selected by the condition at " + lines + ", keeping the original return paths and side-effect order.", true
	}
	return "Isolate the decisions at " + lines + " in a named operation and pass its result to the surrounding code.", true
}

// nestingAdvice returns the advice text, or ok=false for undefined.
func nestingAdvice(branch *ast.Node, source *ast.SourceFile) (string, bool) {
	if !ast.IsIfStatement(branch) {
		return sectionAdvice(branch, source)
	}
	ifStatement := branch.AsIfStatement()
	if ast.IsBinaryExpression(ifStatement.Expression) {
		operator := ifStatement.Expression.AsBinaryExpression().OperatorToken.Kind
		if operator == ast.KindBarBarToken || operator == ast.KindAmpersandAmpersandToken {
			return "Give the compound condition at " + branchAdviceSourceLines(ifStatement.Expression, source) +
				" a domain name and evaluate it at this point to preserve short-circuit order.", true
		}
	}
	statement := ifStatement.ThenStatement
	if ast.IsExpressionStatement(statement) && ast.IsCallExpression(statement.Expression()) {
		if name, found := simpleName(statement.Expression().Expression()); found && name != "" {
			return "Group the condition and the call to " + name + " at " + branchAdviceSourceLines(branch, source) +
				" in one operation. Keep argument evaluation inside the guard.", true
		}
	}
	var outer *ast.Node
	if parent := tsx.Parent(branch); parent != nil && ast.IsBlock(parent) {
		outer = tsx.Parent(parent)
	}
	if outer != nil && ast.IsIfStatement(outer) && outer.AsIfStatement().ThenStatement == tsx.Parent(branch) {
		return "Isolate the branch starting at " + branchAdviceSourceLines(outer.AsIfStatement().Expression, source) +
			" as one operation, keeping its nested conditions and state updates in order.", true
	}
	return sectionAdvice(branch, source)
}

// Inverts a strict comparison in place, negates a bare identifier, and parenthesizes anything else.
func negatedCondition(expression *ast.Node, condition string, source *ast.SourceFile) string {
	if ast.IsIdentifier(expression) {
		return "!" + condition
	}
	if !ast.IsBinaryExpression(expression) {
		return "!(" + condition + ")"
	}
	operatorToken := expression.AsBinaryExpression().OperatorToken
	inverse := ""
	switch operatorToken.Kind {
	case ast.KindEqualsEqualsEqualsToken:
		inverse = "!=="
	case ast.KindExclamationEqualsEqualsToken:
		inverse = "==="
	}
	if inverse == "" {
		return "!(" + condition + ")"
	}
	expressionStart := tsx.Start(source, expression)
	index := tsx.UTF16Len(source.Text()[expressionStart:tsx.Start(source, operatorToken)])
	return jskit.Slice(condition, 0, index) + inverse + jskit.SliceFrom(condition, index+jskit.Length(inverse))
}

// lineAt is lines[index]: ok=false for an index past the end (undefined).
func lineAt(lines []string, index int) (string, bool) {
	if index < 0 || index >= len(lines) {
		return "", false
	}
	return lines[index], true
}

func allBlankOrPrefixed(lines []string, prefix string) bool {
	for _, line := range lines {
		if line != "" && !strings.HasPrefix(line, prefix) {
			return false
		}
	}
	return true
}

// Flip a nested branch only when the next statement is already an unconditional continue.
// Its then-body moves out one scope; limit it to statements that introduce no block bindings.
// loopGuardComparison returns the FindingComparison object (keys in the order of the TS literal), or nil for undefined.
func loopGuardComparison(branch *ast.Node, source *ast.SourceFile) *rule.Object {
	if source.ScriptKind == core.ScriptKindTSX || source.ScriptKind == core.ScriptKindJSX {
		return nil
	}
	body := tsx.Parent(branch)
	var outer *ast.Node
	if body != nil {
		outer = tsx.Parent(body)
	}
	if outer == nil || !ast.IsIfStatement(outer) {
		return nil
	}
	outerIf := outer.AsIfStatement()
	if body != outerIf.ThenStatement ||
		!ast.IsBlock(body) ||
		outerIf.ElseStatement == nil ||
		!ast.IsBlock(outerIf.ElseStatement) ||
		!ast.IsBlock(tsx.Parent(outer)) {
		return nil
	}
	for _, statement := range tsx.Statements(body) {
		if !ast.IsExpressionStatement(statement) && !ast.IsIfStatement(statement) {
			return nil
		}
	}
	statements := tsx.Statements(tsx.Parent(outer))
	outerIndex := -1
	for index, statement := range statements {
		if statement == outer {
			outerIndex = index
			break
		}
	}
	var exit *ast.Node
	if outerIndex+1 < len(statements) {
		exit = statements[outerIndex+1]
	}
	if exit == nil || !ast.IsContinueStatement(exit) || exit.AsContinueStatement().Label != nil {
		return nil
	}
	lineOf := func(offset int) int { return tsx.ECMALine(source, offset) }
	first := lineOf(tsx.Start(source, outer))
	last := lineOf(exit.End() - 1)
	separator := lineOf(body.End()-1) - first
	closeLine := lineOf(outer.End()-1) - first
	start := scanner.GetECMAPositionOfLineAndUTF16Character(source, first, 0)
	text := source.Text()
	if last-first+1 > maximumComparisonLines ||
		tsx.UTF16Len(text[start:exit.End()]) > maximumComparisonCharacters ||
		closeLine != last-first-1 {
		return nil
	}
	raw := lineBreakPattern.Split(text[start:exit.End()])
	indent := leadingBlankPattern.Exec(raw[0]).Groups[0]
	if !allBlankOrPrefixed(raw, indent) {
		return nil
	}
	lines := make([]string, len(raw))
	for index, line := range raw {
		lines[index] = jskit.SliceFrom(line, jskit.Length(indent))
	}
	condition := tsx.Text(source, outerIf.Expression)
	if lines[0] != "if ("+condition+") {" {
		return nil
	}
	if separatorLine, found := lineAt(lines, separator); !found || separatorLine != "} else {" {
		return nil
	}
	if closeText, found := lineAt(lines, closeLine); !found || closeText != "}" {
		return nil
	}
	if continueText, found := lineAt(lines, closeLine+1); !found || continueText != "continue;" {
		return nil
	}
	if lineOf(tsx.Start(source, outerIf.ElseStatement)) != first+separator {
		return nil
	}
	thenLines := sliceLines(lines, 1, separator)
	elseLines := sliceLines(lines, separator+1, closeLine)
	step := ""
	if len(thenLines) > 0 {
		if match := leadingIndentPattern.Exec(thenLines[0]); match != nil {
			step = match.Groups[0]
		}
	}
	if step == "" || len(elseLines) == 0 || !allBlankOrPrefixed(thenLines, step) {
		return nil
	}
	// Dedenting raw multiline literal text would change its value.
	for _, line := range lines {
		if backtickOrBackslashLine.Test(line) {
			return nil
		}
	}
	negation := negatedCondition(outerIf.Expression, condition, source)
	codeLines := []string{"if (" + negation + ") {"}
	codeLines = append(codeLines, elseLines...)
	codeLines = append(codeLines, step+"continue;", "}")
	for _, line := range thenLines {
		codeLines = append(codeLines, jskit.SliceFrom(line, jskit.Length(step)))
	}
	codeLines = append(codeLines, "continue;")
	language := "typescript"
	if source.ScriptKind == core.ScriptKindJS {
		language = "javascript"
	}
	return rule.NewObject().
		Set("line", first+1).
		Set("before", strings.Join(lines, "\n")).
		Set("code", strings.Join(codeLines, "\n")).
		Set("inline", "if ("+condition+") { … } else { … } → if ("+negation+") { …; continue; }").
		Set("note", "Run the original else body and continue immediately when the condition is false. The true path now sits one level closer to the loop.").
		Set("language", language)
}

// sliceLines is lines.slice(start, end) for non-negative offsets.
func sliceLines(lines []string, start int, end int) []string {
	end = min(end, len(lines))
	if start >= end {
		return []string{}
	}
	return lines[start:end]
}
