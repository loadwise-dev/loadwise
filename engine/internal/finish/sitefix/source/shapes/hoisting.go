package shapes

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type freeCheck func(*ast.Node) bool

var (
	neverFree freeCheck = func(*ast.Node) bool { return false }
	ownLineRe           = jsre.MustCompile(`^[ \t]*$`, "")
)

func isUnaryWrite(op ast.Kind) bool {
	return op == ast.KindPlusPlusToken || op == ast.KindMinusMinusToken
}

func isPureKeyword(kind ast.Kind) bool {
	switch kind {
	case ast.KindTrueKeyword, ast.KindFalseKeyword, ast.KindNullKeyword, ast.KindSuperKeyword:
		return true
	}
	return false
}

func allPure(nodes []*ast.Node, isFree freeCheck) bool {
	for _, node := range nodes {
		if !isPure(node, isFree) {
			return false
		}
	}
	return true
}

func isPure(node *ast.Node, isFree freeCheck) bool {
	if isFree == nil {
		isFree = neverFree
	}
	if node == nil || isFree(node) {
		return true
	}
	if ast.IsIdentifier(node) || ast.IsLiteralExpression(node) || node.Kind == ast.KindThisKeyword {
		return true
	}
	if ast.IsFunctionLike(node) || ast.IsRegularExpressionLiteral(node) || isPureKeyword(node.Kind) {
		return true
	}
	if ast.IsParenthesizedExpression(node) || ast.IsNonNullExpression(node) || ast.IsAsExpression(node) ||
		ast.IsSatisfiesExpression(node) || ast.IsTypeAssertion(node) {
		return isPure(node.Expression(), isFree)
	}
	if ast.IsPropertyAccessExpression(node) {
		return isPure(node.Expression(), isFree)
	}
	if ast.IsElementAccessExpression(node) {
		ea := node.AsElementAccessExpression()
		return isPure(ea.Expression, isFree) && isPure(ea.ArgumentExpression, isFree)
	}
	if ast.IsTemplateExpression(node) {
		for _, span := range node.AsTemplateExpression().TemplateSpans.Nodes {
			if !isPure(span.AsTemplateSpan().Expression, isFree) {
				return false
			}
		}
		return true
	}
	if ast.IsPrefixUnaryExpression(node) {
		pue := node.AsPrefixUnaryExpression()
		return !isUnaryWrite(pue.Operator) && isPure(pue.Operand, isFree)
	}
	if ast.IsTypeOfExpression(node) {
		return isPure(node.Expression(), isFree)
	}
	if ast.IsBinaryExpression(node) {
		bin := node.AsBinaryExpression()
		op := bin.OperatorToken.Kind
		if op >= ast.KindFirstAssignment && op <= ast.KindLastAssignment {
			return false
		}
		return isPure(bin.Left, isFree) && isPure(bin.Right, isFree)
	}
	if ast.IsConditionalExpression(node) {
		ce := node.AsConditionalExpression()
		return isPure(ce.Condition, isFree) && isPure(ce.WhenTrue, isFree) && isPure(ce.WhenFalse, isFree)
	}
	if ast.IsArrayLiteralExpression(node) {
		for _, elem := range node.AsArrayLiteralExpression().Elements.Nodes {
			if !isPure(elem, isFree) {
				return false
			}
		}
		return true
	}
	if ast.IsSpreadElement(node) || ast.IsSpreadAssignment(node) {
		return isPure(node.Expression(), isFree)
	}
	if ast.IsObjectLiteralExpression(node) {
		for _, prop := range node.AsObjectLiteralExpression().Properties.Nodes {
			if !isPure(prop, isFree) {
				return false
			}
		}
		return true
	}
	if ast.IsPropertyAssignment(node) {
		return !ast.IsComputedPropertyName(node.Name()) && isPure(node.Initializer(), isFree)
	}
	if ast.IsShorthandPropertyAssignment(node) || ast.IsMethodDeclaration(node) {
		return true
	}
	if ast.IsNewExpression(node) {
		source := ast.GetSourceFileOfNode(node)
		args := node.Arguments()
		if source != nil && fixkit.TextOf(source, node.Expression()) == "Date" && len(args) > 0 {
			return allPure(args, isFree)
		}
		return false
	}
	return false
}

func isSequentialBinaryOp(kind ast.Kind) bool {
	switch kind {
	case ast.KindAmpersandAmpersandToken, ast.KindBarBarToken, ast.KindQuestionQuestionToken,
		ast.KindQuestionQuestionEqualsToken, ast.KindAmpersandAmpersandEqualsToken, ast.KindBarBarEqualsToken:
		return true
	}
	return false
}

func isTransparentKind(node *ast.Node) bool {
	return ast.IsParenthesizedExpression(node) || ast.IsAsExpression(node) || ast.IsNonNullExpression(node) ||
		ast.IsSatisfiesExpression(node) || ast.IsTypeAssertion(node) || ast.IsAwaitExpression(node) ||
		ast.IsSpreadElement(node) || ast.IsSpreadAssignment(node) || ast.IsPropertyAssignment(node) ||
		ast.IsVariableDeclaration(node) || ast.IsVariableStatement(node) || ast.IsReturnStatement(node) ||
		ast.IsExpressionStatement(node) || ast.IsThrowStatement(node)
}

func isHoistStatementList(node *ast.Node) bool {
	return ast.IsBlock(node) || ast.IsSourceFile(node) || ast.IsModuleBlock(node) || ast.IsCaseClause(node)
}

func allPureBefore(list []*ast.Node, child *ast.Node, isFree freeCheck) bool {
	for _, item := range list {
		if item == child {
			break
		}
		if !isPure(item, isFree) {
			return false
		}
	}
	return true
}

func reachesChildPurely(parent *ast.Node, child *ast.Node, isFree freeCheck) bool {
	if isTransparentKind(parent) {
		return true
	}
	if ast.IsVariableDeclarationList(parent) {
		decls := parent.AsVariableDeclarationList().Declarations.Nodes
		return len(decls) > 0 && decls[0] == child
	}
	if ast.IsObjectLiteralExpression(parent) {
		return allPureBefore(parent.AsObjectLiteralExpression().Properties.Nodes, child, isFree)
	}
	if ast.IsArrayLiteralExpression(parent) {
		return allPureBefore(parent.AsArrayLiteralExpression().Elements.Nodes, child, isFree)
	}
	if ast.IsCallExpression(parent) || ast.IsNewExpression(parent) {
		if parent.Expression() == child {
			return true
		}
		if ast.IsOptionalChain(parent) {
			return false
		}
		return isPure(parent.Expression(), isFree) && allPureBefore(parent.Arguments(), child, isFree)
	}
	if ast.IsPropertyAccessExpression(parent) {
		return parent.Expression() == child
	}
	if ast.IsElementAccessExpression(parent) {
		return parent.Expression() == child || (!ast.IsOptionalChain(parent) && isPure(parent.Expression(), isFree))
	}
	if ast.IsBinaryExpression(parent) {
		bin := parent.AsBinaryExpression()
		if bin.Left == child {
			return true
		}
		return !isSequentialBinaryOp(bin.OperatorToken.Kind) && isPure(bin.Left, isFree)
	}
	if ast.IsConditionalExpression(parent) {
		return parent.AsConditionalExpression().Condition == child
	}
	if ast.IsTemplateSpan(parent) {
		return true
	}
	if ast.IsTemplateExpression(parent) {
		for _, span := range parent.AsTemplateExpression().TemplateSpans.Nodes {
			if span == child {
				break
			}
			if !isPure(span.AsTemplateSpan().Expression, isFree) {
				return false
			}
		}
		return true
	}
	if ast.IsForOfStatement(parent) || ast.IsForInStatement(parent) {
		return parent.Expression() == child
	}
	if ast.IsIfStatement(parent) || ast.IsSwitchStatement(parent) {
		return parent.Expression() == child
	}
	return false
}

type hoistAnchorResult struct {
	statement *ast.Node
	arrow     *ast.Node
}

func hoistAnchor(start *ast.Node, isFree freeCheck) *hoistAnchorResult {
	child := start
	for parent := tsx.Parent(start); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if ast.IsStatement(child) && isHoistStatementList(parent) {
			return &hoistAnchorResult{statement: child}
		}
		if ast.IsArrowFunction(parent) && parent.Body() == child {
			return &hoistAnchorResult{arrow: parent}
		}
		if ast.IsFunctionLike(parent) || isHoistStatementList(parent) {
			return nil
		}
		if !reachesChildPurely(parent, child, isFree) {
			return nil
		}
	}
	return nil
}

func startsOwnLine(source *ast.SourceFile, statement *ast.Node) bool {
	text := source.Text()
	start := fixkit.Start(source, statement)
	return ownLineRe.Test(text[fixkit.LineStart(text, start):start])
}
