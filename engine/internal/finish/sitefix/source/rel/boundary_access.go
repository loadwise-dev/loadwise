package rel

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	boundaryAccessNote = "The read now yields undefined instead of throwing when the value is missing, and that undefined flows on to the caller. Add a `?? default` where a value is needed, or answer with a 400 when the input is required."
	maxReadScopeWidth  = 8192
)

func reportedAccess(node *ast.Node) *ast.Node {
	return fixkit.Ancestor(node, func(candidate *ast.Node) bool {
		if ast.IsPropertyAccessExpression(candidate) {
			return candidate.Name() == node
		}
		if ast.IsElementAccessExpression(candidate) {
			arg := candidate.AsElementAccessExpression().ArgumentExpression
			return fixkit.Ancestor(node, func(inner *ast.Node) bool { return inner == arg }) != nil
		}
		return false
	})
}

func isPatternStep(parent *ast.Node, child *ast.Node) bool {
	if parent == nil {
		return false
	}
	return ast.IsParenthesizedExpression(parent) ||
		ast.IsArrayLiteralExpression(parent) ||
		ast.IsObjectLiteralExpression(parent) ||
		ast.IsSpreadElement(parent) ||
		ast.IsSpreadAssignment(parent) ||
		(ast.IsPropertyAssignment(parent) && parent.Initializer() == child)
}

func isDestructuringTarget(node *ast.Node) bool {
	current := node
	insideLiteral := false
	for isPatternStep(tsx.Parent(current), current) {
		current = tsx.Parent(current)
		if ast.IsArrayLiteralExpression(current) || ast.IsObjectLiteralExpression(current) {
			insideLiteral = true
		}
	}
	if !insideLiteral {
		return false
	}
	parent := tsx.Parent(current)
	if parent == nil {
		return false
	}
	if ast.IsBinaryExpression(parent) {
		bin := parent.AsBinaryExpression()
		return bin.OperatorToken.Kind == ast.KindEqualsToken && bin.Left == current
	}
	return (ast.IsForInStatement(parent) || ast.IsForOfStatement(parent)) && parent.Initializer() == current
}

func endsInWriteTarget(access *ast.Node) bool {
	top := access
	for {
		parent := tsx.Parent(top)
		if parent == nil {
			break
		}
		if (isAccess(parent) && parent.Expression() == top) ||
			(ast.IsCallExpression(parent) && parent.Expression() == top) ||
			ast.IsNonNullExpression(parent) ||
			ast.IsParenthesizedExpression(parent) {
			top = parent
			continue
		}
		break
	}
	if isDestructuringTarget(top) {
		return true
	}
	parent := tsx.Parent(top)
	if parent == nil {
		return false
	}
	if ast.IsTaggedTemplateExpression(parent) {
		return parent.AsTaggedTemplateExpression().Tag == top
	}
	if ast.IsDeleteExpression(parent) || ast.IsForInStatement(parent) || ast.IsForOfStatement(parent) {
		return true
	}
	if ast.IsPrefixUnaryExpression(parent) {
		op := parent.AsPrefixUnaryExpression().Operator
		return op == ast.KindPlusPlusToken || op == ast.KindMinusMinusToken
	}
	if ast.IsPostfixUnaryExpression(parent) {
		op := parent.AsPostfixUnaryExpression().Operator
		return op == ast.KindPlusPlusToken || op == ast.KindMinusMinusToken
	}
	return ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().Left == top &&
		isAssignmentOperator(parent.AsBinaryExpression().OperatorToken.Kind)
}

func isStatementLike(node *ast.Node) bool {
	return ast.IsStatement(node) || ast.IsPropertyDeclaration(node) || ast.IsSourceFile(node)
}

func isReadScope(node *ast.Node) bool {
	return isStatementLike(node) || ast.IsFunctionLike(node)
}

func insideWriteTarget(access *ast.Node) bool {
	for current := access; current != nil && !isStatementLike(current) && !ast.IsFunctionLike(current); current = tsx.Parent(current) {
		if isAccess(current) && endsInWriteTarget(current) {
			return true
		}
	}
	return false
}

func sameReceiverReads(source *ast.SourceFile, access *ast.Node) []*ast.Node {
	scope := fixkit.Ancestor(access, isReadScope)
	if scope == nil {
		scope = access
	}
	if scope.End()-scope.Pos() > maxReadScopeWidth &&
		tsx.UTF16Len(source.Text()[scope.Pos():scope.End()]) > maxReadScopeWidth {
		return nil
	}
	receiver := fixkit.TextOf(source, access.Expression())
	var reads []*ast.Node
	pending := []*ast.Node{scope}
	for len(pending) > 0 {
		current := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if current != scope && isReadScope(current) {
			continue
		}
		if isAccess(current) && current.QuestionDotToken() == nil {
			expr := current.Expression()
			exprWidth := expr.End() - fixkit.Start(source, expr)
			if exprWidth == len(receiver) && fixkit.TextOf(source, expr) == receiver {
				reads = append(reads, current)
			}
		}
		tsx.ForEachChild(current, func(child *ast.Node) {
			pending = append(pending, child)
		})
	}
	return reads
}

func isConstructorChain(access *ast.Node) bool {
	current := access
	for {
		parent := tsx.Parent(current)
		if parent == nil {
			break
		}
		if ((isAccess(parent) || ast.IsCallExpression(parent)) && parent.Expression() == current) ||
			ast.IsNonNullExpression(parent) {
			current = parent
			continue
		}
		break
	}
	parent := tsx.Parent(current)
	return parent != nil && ast.IsNewExpression(parent) && parent.Expression() == current
}

func optionalEdit(source *ast.SourceFile, access *ast.Node) (sitefix.Edit, bool) {
	if isConstructorChain(access) {
		return sitefix.Edit{}, false
	}
	isProperty := ast.IsPropertyAccessExpression(access)
	targetKind := ast.KindOpenBracketToken
	replacement := "?.["
	if isProperty {
		targetKind = ast.KindDotToken
		replacement = "?."
	}
	text := source.Text()
	start := access.Expression().End()
	end := access.End()
	scan := scanner.NewScanner()
	scan.SetText(text[start:end])
	scan.SetSkipTrivia(true)
	for {
		tok := scan.Scan()
		if tok == ast.KindEndOfFile {
			break
		}
		if tok == targetKind {
			pos := start + scan.TokenStart()
			return sitefix.Edit{Start: pos, End: pos + 1, NewText: replacement}, true
		}
	}
	return sitefix.Edit{}, false
}

func optionalAccessFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	access := reportedAccess(input.Node)
	if access == nil || access.QuestionDotToken() != nil {
		return nil
	}
	reads := sameReceiverReads(source, access)
	if reads == nil {
		return nil
	}
	for _, read := range reads {
		if insideWriteTarget(read) {
			return nil
		}
	}
	edits := make([]sitefix.Edit, 0, len(reads))
	for _, read := range reads {
		edit, ok := optionalEdit(source, read)
		if !ok {
			return nil
		}
		edits = append(edits, edit)
	}
	return &sitefix.Result{Edits: edits, Note: boundaryAccessNote, RequiresReview: true}
}
