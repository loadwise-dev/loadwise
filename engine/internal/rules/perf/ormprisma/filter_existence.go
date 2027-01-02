package ormprisma

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/reportcontextunit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type filterSyntax struct {
	logicalOperators   map[ast.Kind]bool
	predicateOperators map[ast.Kind]bool
	mirroredOperators  map[ast.Kind]ast.Kind
	existenceTests     map[float64]map[ast.Kind]string
}

var filterSyntaxKey = rule.NewKey[*filterSyntax]("R-perf-orm-prisma.filterSyntax")

func syntaxTables(context *rule.Context) *filterSyntax {
	return filterSyntaxKey.InFile(context, func() *filterSyntax {
		return &filterSyntax{
			logicalOperators: map[ast.Kind]bool{
				ast.KindAmpersandAmpersandToken: true, ast.KindBarBarToken: true,
			},
			predicateOperators: map[ast.Kind]bool{
				ast.KindAmpersandAmpersandToken: true, ast.KindBarBarToken: true,
				ast.KindQuestionQuestionToken: true, ast.KindEqualsEqualsEqualsToken: true,
				ast.KindExclamationEqualsEqualsToken: true, ast.KindLessThanToken: true,
				ast.KindLessThanEqualsToken: true, ast.KindGreaterThanToken: true,
				ast.KindGreaterThanEqualsToken: true,
			},
			mirroredOperators: map[ast.Kind]ast.Kind{
				ast.KindLessThanToken:          ast.KindGreaterThanToken,
				ast.KindGreaterThanToken:       ast.KindLessThanToken,
				ast.KindLessThanEqualsToken:    ast.KindGreaterThanEqualsToken,
				ast.KindGreaterThanEqualsToken: ast.KindLessThanEqualsToken,
			},
			existenceTests: map[float64]map[ast.Kind]string{
				0: {
					ast.KindExclamationEqualsEqualsToken: "some()",
					ast.KindExclamationEqualsToken:       "some()",
					ast.KindEqualsEqualsEqualsToken:      "!some()",
					ast.KindEqualsEqualsToken:            "!some()",
					ast.KindGreaterThanToken:             "some()",
					ast.KindLessThanEqualsToken:          "!some()",
				},
				1: {
					ast.KindGreaterThanEqualsToken: "some()",
					ast.KindLessThanToken:          "!some()",
				},
			},
		}
	})
}

func existenceComparison(length *ast.Node, context *rule.Context) string {
	expression := sharedmisc.OutermostExpression(length)
	parent := tsx.Parent(expression)
	if !ast.IsBinaryExpression(parent) {
		return ""
	}
	binary := parent.AsBinaryExpression()
	lengthOnLeft := tsx.Unreparse(binary.Left) == expression
	other := binary.Left
	if lengthOnLeft {
		other = binary.Right
	}
	other = ast.SkipOuterExpressions(other, ast.OEKAll)
	if !ast.IsNumericLiteral(other) {
		return ""
	}
	normalized := binary.OperatorToken.Kind
	tables := syntaxTables(context)
	if mirrored, ok := tables.mirroredOperators[normalized]; !lengthOnLeft && ok {
		normalized = mirrored
	}
	value, ok := jskit.ToNumber(other.Text())
	if !ok {
		return ""
	}
	return tables.existenceTests[value][normalized]
}

func isBooleanConversion(node *ast.Node, context *rule.Context) bool {
	return ast.IsCallExpression(node) && len(tsx.Arguments(node)) == 1 && isLibraryBoolean(node.Expression(), context)
}

var booleanChanged = rule.NewKey[bool]("ormprisma.booleanChanged")

func isLibraryBoolean(expression *ast.Node, context *rule.Context) bool {
	callee := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if !ast.IsIdentifier(callee) || callee.Text() != "Boolean" {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(callee)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if !reportcontextunit.IsDefaultLibrary(context, ast.GetSourceFileOfNode(declaration)) {
			return false
		}
	}
	return true
}

func isBooleanPredicate(callee *ast.Node, context *rule.Context) bool {
	if !isLibraryBoolean(callee, context) {
		return false
	}
	return !booleanChanged.InFile(context, func() bool {
		changed := false
		tsx.ForEachDescendant(ast.GetSourceFileOfNode(callee).AsNode(), func(node *ast.Node) {
			if changed || !ast.IsIdentifier(node) {
				return
			}
			switch node.Text() {
			case "Boolean":
				changed = ast.IsAssignmentTarget(sharedmisc.OutermostExpression(node))
			case "globalThis", "global", "window", "self":
				if !coresyntaxast.IsUnshadowedGlobal(node, node.Text(), context.Checker) {
					return
				}
				// Escapes and dynamic keys can replace Boolean without a direct assignment.
				root := sharedmisc.OutermostExpression(node)
				access := tsx.Parent(root)
				if (!ast.IsPropertyAccessExpression(access) && !ast.IsElementAccessExpression(access)) || access.Expression() != root {
					changed = true
					return
				}
				member, known := coresyntaxast.StaticMemberName(access)
				target := sharedmisc.OutermostExpression(access)
				changed = !known || member == "globalThis" || member == "global" || member == "window" || member == "self" ||
					(member == "Boolean" && (ast.IsAssignmentTarget(target) || ast.IsDeleteExpression(tsx.Parent(target))))
			}
		})
		return changed
	})
}

func consumesTruthiness(length *ast.Node, context *rule.Context) bool {
	expression := sharedmisc.OutermostExpression(length)
	parent := tsx.Parent(expression)
	for ast.IsBinaryExpression(parent) && syntaxTables(context).logicalOperators[parent.AsBinaryExpression().OperatorToken.Kind] {
		expression = sharedmisc.OutermostExpression(parent)
		parent = tsx.Parent(expression)
	}
	switch parent.Kind {
	case ast.KindIfStatement, ast.KindWhileStatement, ast.KindDoStatement:
		return tsx.Unreparse(parent.Expression()) == expression
	case ast.KindConditionalExpression:
		return tsx.Unreparse(parent.AsConditionalExpression().Condition) == expression
	case ast.KindForStatement:
		return tsx.Unreparse(parent.AsForStatement().Condition) == expression
	}
	if isBooleanConversion(parent, context) {
		return true
	}
	return ast.IsPrefixUnaryExpression(parent) && parent.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken
}

// Early exit changes how many times the predicate runs. Accept simple tests
// with recognized operations so callbacks with visible side effects stay intact.
func simpleTest(expression *ast.Node, context *rule.Context) bool {
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if ast.IsIdentifier(value) || ast.IsStringLiteralLike(value) || ast.IsNumericLiteral(value) ||
		value.Kind == ast.KindTrueKeyword || value.Kind == ast.KindFalseKeyword || value.Kind == ast.KindNullKeyword {
		return true
	}
	if ast.IsPrefixUnaryExpression(value) {
		prefix := value.AsPrefixUnaryExpression()
		return prefix.Operator == ast.KindExclamationToken && simpleTest(prefix.Operand, context)
	}
	if ast.IsBinaryExpression(value) {
		binary := value.AsBinaryExpression()
		return syntaxTables(context).predicateOperators[binary.OperatorToken.Kind] &&
			simpleTest(binary.Left, context) && simpleTest(binary.Right, context)
	}
	if ast.IsPropertyAccessExpression(value) {
		property := context.Checker.GetSymbolAtLocation(value.Name())
		if property != nil && slices.ContainsFunc(property.Declarations, ast.IsGetAccessorDeclaration) {
			return false
		}
		return simpleTest(value.Expression(), context)
	}
	if ast.IsCallExpression(value) {
		callee := tsx.Unreparse(value.Expression())
		args := tsx.Arguments(value)
		if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "includes" && len(args) == 1 {
			name, _ := collections.StandardInterface(value, context.Checker)
			switch name {
			case "Array", "ReadonlyArray", "String":
				return simpleTest(callee.Expression(), context) && simpleTest(args[0], context)
			}
		}
	}
	return false
}

const filterExistenceRule = "filter-for-existence"

// CheckFilterExistence takes a nil predicate where TypeScript has undefined.
func CheckFilterExistence(call *ast.Node, context *rule.Context, predicate *ast.Node) {
	arguments := tsx.Arguments(call)
	proofOnly := context.Scan.ProofOnly(filterExistenceRule)
	if len(arguments) != 1 || (predicate == nil && (proofOnly || !isBooleanPredicate(arguments[0], context))) {
		return
	}
	length := tsx.Parent(sharedmisc.OutermostExpression(call))
	if !ast.IsPropertyAccessExpression(length) || length.Name().Text() != "length" || ast.IsOptionalChain(length) {
		return
	}
	replacement := existenceComparison(length, context)
	var details *rule.Object
	if replacement != "" && predicate != nil && nestedExistence(call, predicate, length, context) {
		details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.NestedFilter)
	} else if proofOnly {
		return
	}
	if replacement == "" && consumesTruthiness(length, context) {
		replacement = "some()"
	}
	callee := tsx.Unreparse(call.Expression())
	if replacement == "" || !collections.IsStandardArrayCall(call, context.Checker) || !ast.IsPropertyAccessExpression(callee) {
		return
	}
	if predicate != nil && !simpleFilterPredicate(predicate, context) {
		return
	}
	context.Report(callee.Name(), filterExistenceRule,
		"filter() scans every element and allocates all matches only for an existence check. Use `"+replacement+"` with the same predicate; it stops at the first match, provided the predicate has no side effects.", "", details)
}

func simpleFilterPredicate(predicate *ast.Node, context *rule.Context) bool {
	for _, parameter := range tsx.Parameters(predicate) {
		if parameter.Initializer() != nil || !ast.IsIdentifier(parameter.Name()) {
			return false
		}
	}
	condition := tsx.Unreparse(predicate.Body())
	if ast.IsBlock(condition) {
		statements := tsx.Statements(condition)
		if len(statements) != 1 || !ast.IsReturnStatement(statements[0]) || statements[0].Expression() == nil {
			return false
		}
		condition = tsx.Unreparse(statements[0].Expression())
	}
	return simpleTest(condition, context)
}
