// Port of lib/maintainability/analysis/advisory-context.ts.
package maintanalysis

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// skipOuterExpressions is ts.skipOuterExpressions(expression) with its default kinds.
func skipOuterExpressions(expression *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(expression, ast.OEKAll)
}

// selectorKey returns "" where the TS returns undefined (a key is never empty).
func selectorKey(expression *ast.Node) string {
	node := skipOuterExpressions(expression)
	if ast.IsIdentifier(node) {
		return node.Text()
	}
	if ast.IsPropertyAccessExpression(node) && ast.IsIdentifier(node.Expression()) {
		return node.Expression().Text() + "." + node.Name().Text()
	}
	if ast.IsStringLiteralLike(node) {
		return jskit.JSONStringify(node.Text())
	}
	if ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsEqualsEqualsToken {
		binary := node.AsBinaryExpression()
		left := selectorKey(binary.Left)
		right := selectorKey(binary.Right)
		if left != "" && right != "" {
			return "(" + left + "===" + right + ")"
		}
	}
	return ""
}

// TextChoiceContext returns the advisory context text, or ok=false when the TS returns undefined.
// Only standalone data or static markup qualifies. A component that also performs
// business logic keeps its advisory even if most of its strings use one selector.
func TextChoiceContext(body *ast.Node, score int, threshold int) (string, bool) {
	if score < threshold {
		return "", false
	}
	locals := map[string]bool{}
	// selector is "" where the TS holds undefined (a selector key is never empty).
	selector := ""
	choices := 0
	var literalData func(expression *ast.Node) bool
	literalData = func(expression *ast.Node) bool {
		node := skipOuterExpressions(expression)
		if ast.IsConditionalExpression(node) {
			conditional := node.AsConditionalExpression()
			key := selectorKey(conditional.Condition)
			if key == "" ||
				(selector != "" && key != selector) ||
				!ast.IsStringLiteralLike(conditional.WhenTrue) ||
				!ast.IsStringLiteralLike(conditional.WhenFalse) {
				return false
			}
			selector = key
			choices++
			return true
		}
		if ast.IsObjectLiteralExpression(node) {
			for _, property := range node.AsObjectLiteralExpression().Properties.Nodes {
				if ast.IsPropertyAssignment(property) &&
					!ast.IsComputedPropertyName(property.Name()) &&
					literalData(property.Initializer()) {
					continue
				}
				if ast.IsShorthandPropertyAssignment(property) &&
					locals[property.Name().Text()] &&
					property.AsShorthandPropertyAssignment().ObjectAssignmentInitializer == nil {
					continue
				}
				return false
			}
			return true
		}
		if ast.IsArrayLiteralExpression(node) {
			for _, element := range node.AsArrayLiteralExpression().Elements.Nodes {
				if !literalData(element) {
					return false
				}
			}
			return true
		}
		if ast.IsJsxFragment(node) {
			for _, child := range node.AsJsxFragment().Children.Nodes {
				if !literalData(child) {
					return false
				}
			}
			return true
		}
		if ast.IsJsxElement(node) || ast.IsJsxSelfClosingElement(node) {
			tag := node
			if ast.IsJsxElement(node) {
				tag = node.AsJsxElement().OpeningElement
			}
			tagName := tag.TagName()
			if !ast.IsIdentifier(tagName) || !isLowercaseStart(tagName.Text()) {
				return false
			}
			for _, attribute := range tag.Attributes().AsJsxAttributes().Properties.Nodes {
				if !ast.IsJsxAttribute(attribute) {
					return false
				}
				attributeInitializer := attribute.Initializer()
				if attributeInitializer != nil && !ast.IsStringLiteral(attributeInitializer) {
					return false
				}
			}
			if ast.IsJsxElement(node) {
				for _, child := range node.AsJsxElement().Children.Nodes {
					if !literalData(child) {
						return false
					}
				}
			}
			return true
		}
		if ast.IsJsxExpression(node) {
			jsxExpression := node.AsJsxExpression()
			return jsxExpression.DotDotDotToken == nil && (jsxExpression.Expression == nil || literalData(jsxExpression.Expression))
		}
		return ast.IsStringLiteralLike(node) ||
			ast.IsNumericLiteral(node) ||
			ast.IsJsxText(node) ||
			node.Kind == ast.KindTrueKeyword ||
			node.Kind == ast.KindFalseKeyword ||
			node.Kind == ast.KindNullKeyword ||
			(ast.IsIdentifier(node) && locals[node.Text()])
	}
	// A local counts only when it is a plain identifier bound to a selector or literal data.
	acceptLocal := func(declaration *ast.Node) bool {
		initializer := declaration.Initializer()
		if !ast.IsIdentifier(declaration.Name()) ||
			initializer == nil ||
			(selectorKey(initializer) == "" && !literalData(initializer)) {
			return false
		}
		locals[declaration.Name().Text()] = true
		return true
	}
	result := body
	if ast.IsBlock(body) {
		statements := tsx.Statements(body)
		if len(statements) == 0 {
			return "", false
		}
		last := statements[len(statements)-1]
		if !ast.IsReturnStatement(last) || last.Expression() == nil {
			return "", false
		}
		for _, statement := range statements[:len(statements)-1] {
			if !ast.IsVariableStatement(statement) {
				return "", false
			}
			declarationList := statement.AsVariableStatement().DeclarationList
			if !coresyntaxast.HasBitFlag(declarationList.LoadFlags(), ast.NodeFlagsConst) {
				return "", false
			}
			for _, declaration := range declarationList.AsVariableDeclarationList().Declarations.Nodes {
				if !acceptLocal(declaration) {
					return "", false
				}
			}
		}
		result = last.Expression()
	}
	if literalData(result) && choices >= threshold-1 && score == choices+1 {
		return "This function returns literal data or static markup, repeatedly selecting text with the same condition.", true
	}
	return "", false
}

// isLowercaseStart is /^[a-z]/.test(text).
func isLowercaseStart(text string) bool {
	return text != "" && text[0] >= 'a' && text[0] <= 'z'
}

func LoopGuard(node *ast.Node, ancestors int) bool {
	if ancestors < 2 || !ast.IsIfStatement(node) || node.AsIfStatement().ElseStatement != nil {
		return false
	}
	body := node.AsIfStatement().ThenStatement
	guard := body
	if ast.IsBlock(body) && len(tsx.Statements(body)) == 1 {
		guard = tsx.Statements(body)[0]
	}
	return ast.IsContinueStatement(guard) && guard.AsContinueStatement().Label == nil
}

// PatchMappingContext returns the advisory context text, or ok=false when the TS returns undefined.
func PatchMappingContext(body *ast.Node, score int, threshold int) (string, bool) {
	if !ast.IsBlock(body) || len(tsx.Statements(body)) < threshold-1 {
		return "", false
	}
	copied := map[string]bool{}
	written := map[string]bool{}
	// source and target are "" where the TS holds undefined (an identifier text is never empty).
	source, target := "", ""
	var omissionGuard func(condition *ast.Node) bool
	omissionGuard = func(condition *ast.Node) bool {
		condition = skipOuterExpressions(condition)
		if !ast.IsBinaryExpression(condition) {
			return false
		}
		binary := condition.AsBinaryExpression()
		if binary.OperatorToken.Kind == ast.KindAmpersandAmpersandToken {
			return omissionGuard(binary.Left) && omissionGuard(binary.Right)
		}
		field := binary.Left
		if binary.OperatorToken.Kind != ast.KindExclamationEqualsEqualsToken ||
			!ast.IsIdentifier(binary.Right) ||
			binary.Right.Text() != "undefined" ||
			!ast.IsPropertyAccessExpression(field) ||
			!ast.IsIdentifier(field.Expression()) {
			return false
		}
		if source == "" {
			source = field.Expression().Text()
		}
		return field.Expression().Text() == source
	}
	var projection func(expression *ast.Node) bool
	projection = func(expression *ast.Node) bool {
		if ast.IsPropertyAccessExpression(expression) && ast.IsIdentifier(expression.Expression()) {
			return expression.Expression().Text() == source
		}
		if expression.Kind == ast.KindNullKeyword {
			return true
		}
		if ast.IsConditionalExpression(expression) {
			conditional := expression.AsConditionalExpression()
			return projection(conditional.Condition) && projection(conditional.WhenTrue) && projection(conditional.WhenFalse)
		}
		if ast.IsBinaryExpression(expression) {
			binary := expression.AsBinaryExpression()
			switch binary.OperatorToken.Kind {
			case ast.KindQuestionQuestionToken, ast.KindAmpersandAmpersandToken,
				ast.KindExclamationEqualsEqualsToken, ast.KindEqualsEqualsEqualsToken:
				return projection(binary.Left) && projection(binary.Right)
			}
		}
		if ast.IsNewExpression(expression) {
			arguments := expression.AsNewExpression().Arguments
			return ast.IsIdentifier(expression.Expression()) &&
				expression.Expression().Text() == "Date" &&
				arguments != nil && len(arguments.Nodes) == 0
		}
		if !ast.IsCallExpression(expression) || len(expression.Arguments()) != 0 || !ast.IsPropertyAccessExpression(expression.Expression()) {
			return false
		}
		callee := expression.Expression()
		switch callee.Name().Text() {
		case "trim", "toLowerCase", "toUpperCase":
			return projection(callee.Expression())
		}
		return false
	}
	for _, clause := range tsx.Statements(body) {
		if !ast.IsIfStatement(clause) || clause.AsIfStatement().ElseStatement != nil || !omissionGuard(clause.Expression()) {
			return "", false
		}
		thenStatement := clause.AsIfStatement().ThenStatement
		writes := []*ast.Node{thenStatement}
		if ast.IsBlock(thenStatement) {
			writes = tsx.Statements(thenStatement)
		}
		if len(writes) == 0 {
			return "", false
		}
		for _, statement := range writes {
			if !ast.IsExpressionStatement(statement) {
				return "", false
			}
			store := statement.Expression()
			if !ast.IsBinaryExpression(store) {
				return "", false
			}
			storeBinary := store.AsBinaryExpression()
			if storeBinary.OperatorToken.Kind != ast.KindEqualsToken ||
				!ast.IsPropertyAccessExpression(storeBinary.Left) ||
				!ast.IsIdentifier(storeBinary.Left.Expression()) ||
				!projection(storeBinary.Right) {
				return "", false
			}
			storeTarget := storeBinary.Left.Expression().Text()
			if target == "" {
				target = storeTarget
			}
			field := storeBinary.Left.Name().Text()
			if source == target || target != storeTarget || written[field] {
				return "", false
			}
			written[field] = true
			guard := skipOuterExpressions(clause.Expression())
			if len(writes) == 1 &&
				ast.IsBinaryExpression(guard) &&
				ast.IsPropertyAccessExpression(guard.AsBinaryExpression().Left) &&
				guard.AsBinaryExpression().Left.Name().Text() == field &&
				ast.IsPropertyAccessExpression(storeBinary.Right) &&
				storeBinary.Right.Name().Text() == field {
				copied[field] = true
			}
		}
	}
	if len(copied) >= threshold-1 && score-len(copied) < threshold && len(copied)*2 > score {
		return "Most decisions copy distinct optional fields between the same two objects when the input field is present.", true
	}
	return "", false
}
