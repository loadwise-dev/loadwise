package maint

import (
	"regexp"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/quality"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// strayConsole is stray-console.ts: route the call through the logger already in the file.
func (r *run) strayConsole(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	call := tsx.FindAncestor(input.Node, func(candidate *ast.Node) bool {
		_, ok := quality.ConsoleMethodOf(candidate)
		return ok
	})
	if call == nil || !ast.IsCallExpression(call) {
		return nil
	}
	target := quality.LoggerReplacementOf(input.File.Source, call)
	if target == nil {
		return nil
	}
	callee := call.Expression()
	return &sitefix.Result{
		Edits:          []sitefix.Edit{{Start: start(callee), End: callee.End(), NewText: target.Replacement}},
		RequiresReview: true,
		Note:           "Routes the call through the logger already in this file. Check that the logger accepts these arguments (structured loggers such as pino take the data object first), and that the level suits the message.",
	}
}

var typeScriptSourceName = regexp.MustCompile(`(?i)\.(?:[cm]?ts|tsx)$`)

// inertInitializer: even a call that doesn't mention the name can invoke a hoisted function which reads the binding
// before its initializer has finished.
func inertInitializer(value *ast.Node) bool {
	if value == nil {
		return false
	}
	switch value.Kind {
	case ast.KindNumericLiteral, ast.KindStringLiteral, ast.KindNoSubstitutionTemplateLiteral, ast.KindTrueKeyword,
		ast.KindFalseKeyword, ast.KindNullKeyword:
		return true
	}
	return false
}

func varConflicts(scope *ast.Node, name *ast.Node, declaration *ast.Node) bool {
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) {
			if node.Text() == "eval" {
				return true
			}
			if node != name && node.Text() == name.Text() {
				if node.Pos() < declaration.End() {
					return true
				}
				if owner := parent(node); owner != nil && owner.Name() == node {
					return true
				}
			}
		}
		return someChild(node, visit)
	}
	return visit(scope)
}

// varDeclaration is var-declaration.ts: the first local declaration becomes `let`.
func (r *run) varDeclaration(input sitefix.Input) *sitefix.Result {
	node, file := input.Node, input.File
	if node == nil || file == nil || file.Source == nil || !typeScriptSourceName.MatchString(file.Source.FileName()) ||
		jsv.Truthy(input.Finding.Get("contextualReason")) {
		return nil
	}
	if node.Kind != ast.KindVariableDeclarationList || len(node.AsVariableDeclarationList().Declarations.Nodes) != 1 {
		return nil
	}
	offset := start(node)
	if node.Flags&ast.NodeFlagsBlockScoped != 0 || slice(file.Source.Text(), offset, offset+3) != "var" {
		return nil
	}
	line, character := tsx.ECMALineAndCharacter(file.Source, offset)
	findingLine, _ := input.Finding.Number("line")
	findingColumn, _ := input.Finding.Number("column")
	if float64(line+1) != findingLine || float64(character+1) != findingColumn {
		return nil
	}
	statement := parent(node)
	if statement == nil || statement.Kind != ast.KindVariableStatement || len(modifierNodes(statement)) > 0 {
		return nil
	}
	block := parent(statement)
	if block == nil || block.Kind != ast.KindBlock || !ast.IsFunctionLike(parent(block)) {
		return nil
	}
	if statements := tsx.Statements(block); len(statements) == 0 || statements[0] != statement {
		return nil
	}
	declaration := node.AsVariableDeclarationList().Declarations.Nodes[0]
	name := declaration.Name()
	if !ast.IsIdentifier(name) || !inertInitializer(tsx.Unreparse(declaration.Initializer())) || name.Text() == "arguments" ||
		name.Text() == "let" {
		return nil
	}
	if varConflicts(parent(block), name, declaration) {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{{Start: offset, End: offset + 3, NewText: "let"}},
		Note:  "The first local declaration can keep its assignments with a block-scoped let.",
	}
}

// hasCommentBetween is performance/site-fixes/helpers.ts hasCommentBetween: whether the text between from and to
// holds a comment, scanning template substitutions and regular expressions as the parser would.
func hasCommentBetween(text string, from int, to int) bool {
	scan := scanner.NewScanner()
	scan.SetSkipTrivia(false)
	scan.SetScriptTarget(core.ScriptTargetLatest)
	scan.SetLanguageVariant(core.LanguageVariantStandard)
	scan.SetText(slice(text, from, to))
	var substitutionBraces []int
	previous := ast.KindUnknown
	hasPrevious := false
	for {
		token := scan.Scan()
		switch {
		case token == ast.KindEndOfFile:
			return false
		case token == ast.KindSingleLineCommentTrivia || token == ast.KindMultiLineCommentTrivia:
			return true
		case token == ast.KindCloseBraceToken && len(substitutionBraces) > 0 && substitutionBraces[len(substitutionBraces)-1] == 0:
			token = scan.ReScanTemplateToken(false)
		case (token == ast.KindSlashToken || token == ast.KindSlashEqualsToken) && startsRegex(previous, hasPrevious):
			token = scan.ReScanSlashToken()
		}
		depth := len(substitutionBraces) - 1
		switch {
		case token == ast.KindTemplateHead:
			substitutionBraces = append(substitutionBraces, 0)
		case token == ast.KindTemplateTail:
			if depth >= 0 {
				substitutionBraces = substitutionBraces[:depth]
			}
		case depth < 0:
		case token == ast.KindOpenBraceToken:
			substitutionBraces[depth]++
		case token == ast.KindCloseBraceToken:
			substitutionBraces[depth]--
		}
		if token != ast.KindWhitespaceTrivia && token != ast.KindNewLineTrivia {
			previous, hasPrevious = token, true
		}
	}
}

var valueEndTokens = map[ast.Kind]bool{
	ast.KindIdentifier: true, ast.KindPrivateIdentifier: true, ast.KindNumericLiteral: true, ast.KindBigIntLiteral: true,
	ast.KindStringLiteral: true, ast.KindRegularExpressionLiteral: true, ast.KindNoSubstitutionTemplateLiteral: true,
	ast.KindTemplateTail: true, ast.KindCloseParenToken: true, ast.KindCloseBracketToken: true,
	ast.KindCloseBraceToken: true, ast.KindPlusPlusToken: true, ast.KindMinusMinusToken: true, ast.KindThisKeyword: true,
	ast.KindSuperKeyword: true, ast.KindTrueKeyword: true, ast.KindFalseKeyword: true, ast.KindNullKeyword: true,
}

// startsRegex: after anything but a value a slash starts a regular expression.
func startsRegex(previous ast.Kind, hasPrevious bool) bool {
	if !hasPrevious {
		return true
	}
	contextual := previous > ast.KindLastFutureReservedWord && previous <= ast.KindLastKeyword
	return !contextual && !valueEndTokens[previous]
}
