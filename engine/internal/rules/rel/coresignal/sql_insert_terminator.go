// Port of lib/reliability/sql-insert-terminator.ts.
package coresignal

import (
	"slices"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreresource"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/relmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var (
	insertWhitespace = jsre.MustCompile(`\\s[+*]|\s+`, "g")
	insertHeader     = jsre.MustCompile(`^\^?INSERT INTO (?:[A-Z_]\w*\b|"[A-Z_]\w*"|\x60[A-Z_]\w*\x60)(.*?) VALUES$`, "i")
	insertMarker     = jsre.MustCompile("INSERT", "i")
)

// Match a literal INSERT header followed by one bounded set of known wildcard forms.
// A quoted-string alternative or a delimiter-aware parser must never match this grammar.
func valuesCapture(literal string) int {
	end := strings.LastIndexByte(literal, '/')
	if end < 1 || !strings.Contains(literal[end+1:], "g") {
		return 0
	}
	pattern := literal[1:end]
	tail := `([\s\S]*?);`
	if !strings.HasSuffix(pattern, tail) {
		tail = "(.*?);"
	}
	if !strings.HasSuffix(pattern, tail) {
		return 0
	}
	header := jskit.Trim(insertWhitespace.Replace(strings.TrimSuffix(pattern, tail), func(*jsre.Match) string { return " " }))
	tableAndColumns := insertHeader.Exec(header)
	if tableAndColumns == nil {
		return 0
	}
	switch jskit.Trim(tableAndColumns.Groups[1]) {
	case "":
		return 1
	case `\(([^)]+)\)`:
		return 2
	}
	return 0
}

type loopMatchResult struct {
	pattern string
	match   string
}

func loopMatch(loop *ast.Node) *loopMatchResult {
	if !ast.IsBlock(loop.Statement()) {
		return nil
	}
	condition := ast.SkipOuterExpressions(loop.Expression(), ast.OEKAll)
	if !ast.IsBinaryExpression(condition) {
		return nil
	}
	comparison := condition.AsBinaryExpression()
	operator := comparison.OperatorToken.Kind
	if (operator != ast.KindExclamationEqualsEqualsToken && operator != ast.KindExclamationEqualsToken) || tsx.Unreparse(comparison.Right).Kind != ast.KindNullKeyword {
		return nil
	}
	assignment := ast.SkipOuterExpressions(comparison.Left, ast.OEKAll)
	if !ast.IsBinaryExpression(assignment) {
		return nil
	}
	binary := assignment.AsBinaryExpression()
	left, right := tsx.Unreparse(binary.Left), tsx.Unreparse(binary.Right)
	if binary.OperatorToken.Kind != ast.KindEqualsToken || !ast.IsIdentifier(left) || !ast.IsCallExpression(right) {
		return nil
	}
	method := tsx.Unreparse(right.Expression())
	if !ast.IsPropertyAccessExpression(method) || method.Name().Text() != "exec" || !ast.IsIdentifier(tsx.Unreparse(method.Expression())) {
		return nil
	}
	return &loopMatchResult{pattern: tsx.Unreparse(method.Expression()).Text(), match: left.Text()}
}

// Require a direct use of the VALUES capture in the loop body. A test for an INSERT
// header, or code using only the captured column list, does not extract values this way.
func consumesCapture(body *ast.Node, match string, index int) bool {
	if !ast.IsBlock(body) {
		return false
	}
	for _, statement := range tsx.Statements(body) {
		if ast.IsExpressionStatement(statement) && ast.IsCallExpression(tsx.Unreparse(statement.Expression())) && !strings.Contains(tsx.Text(ast.GetSourceFileOfNode(statement), statement), match) {
			continue
		}
		if !ast.IsVariableStatement(statement) {
			break
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if !ast.IsIdentifier(declaration.Name()) || declaration.Name().Text() == match {
				return false
			}
			if declaration.Initializer() == nil {
				continue
			}
			value := ast.SkipOuterExpressions(declaration.Initializer(), ast.OEKAll)
			if !ast.IsElementAccessExpression(value) {
				continue
			}
			receiver := tsx.Unreparse(value.Expression())
			argument := tsx.Unreparse(value.AsElementAccessExpression().ArgumentExpression)
			if ast.IsIdentifier(receiver) && receiver.Text() == match && ast.IsNumericLiteral(argument) {
				if number, ok := jskit.ToNumber(argument.Text()); ok && number == float64(index) {
					return true
				}
			}
		}
	}
	return false
}

func CheckInsertTerminators(source *ast.SourceFile, file string) []*rule.Finding {
	findings := []*rule.Finding{}
	if !insertMarker.Test(source.Text()) || !strings.Contains(source.Text(), ".exec") || coreresource.IsVendoredOrGenerated(source, file) {
		return findings
	}
	relmisc.WalkNodes(source.AsNode(), func(loop *ast.Node) bool {
		if !ast.IsWhileStatement(loop) {
			return false
		}
		parent := tsx.Parent(loop)
		if !ast.IsBlock(parent) && !ast.IsSourceFile(parent) {
			return false
		}
		match := loopMatch(loop)
		if match == nil {
			return false
		}
		siblings := tsx.Statements(parent)
		for index := slices.Index(siblings, loop) - 1; index >= 0; index-- {
			previous := siblings[index]
			if !ast.IsVariableStatement(previous) {
				continue
			}
			list := previous.AsVariableStatement().DeclarationList
			var declaration *ast.Node
			for _, candidate := range list.AsVariableDeclarationList().Declarations.Nodes {
				if ast.IsIdentifier(candidate.Name()) && candidate.Name().Text() == match.pattern {
					declaration = candidate
					break
				}
			}
			if declaration == nil {
				continue
			}
			regex := tsx.Unreparse(declaration.Initializer())
			if !coresyntaxast.HasBitFlag(list.Flags, ast.NodeFlagsConst) || regex == nil || !ast.IsRegularExpressionLiteral(regex) {
				return false
			}
			capture := valuesCapture(regex.Text())
			if capture == 0 || !consumesCapture(loop.Statement(), match.match, capture) {
				return false
			}
			line, character := tsx.ECMALineAndCharacter(source, tsx.Start(source, regex))
			findings = append(findings, rule.NewFinding(file, line+1, character+1, "sql-insert-truncated-at-semicolon",
				"This SQL dump parser cuts INSERT values at the first semicolon, even inside a quoted field such as 'tea; coffee'. Read statements with a parser for the dump's SQL dialect, or track quoting and escapes before treating a semicolon as a terminator."))
			return false
		}
		return false
	}, nil)
	return findings
}
