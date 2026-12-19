// Port of lib/performance/orm/filter-existence.ts.
package ormprisma

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/reportcontextunit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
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
	if !ast.IsCallExpression(node) || len(tsx.Arguments(node)) != 1 {
		return false
	}
	callee := ast.SkipOuterExpressions(node.Expression(), ast.OEKAll)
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
		if property != nil {
			for _, declaration := range property.Declarations {
				if ast.IsGetAccessorDeclaration(declaration) {
					return false
				}
			}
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

// CheckFilterExistence takes a nil predicate where TypeScript has undefined.
func CheckFilterExistence(call *ast.Node, context *rule.Context, predicate *ast.Node) {
	if predicate == nil || len(tsx.Arguments(call)) != 1 {
		return
	}
	length := tsx.Parent(sharedmisc.OutermostExpression(call))
	if !ast.IsPropertyAccessExpression(length) || length.Name().Text() != "length" || ast.IsOptionalChain(length) {
		return
	}
	replacement := existenceComparison(length, context)
	if replacement == "" && consumesTruthiness(length, context) {
		replacement = "some()"
	}
	callee := tsx.Unreparse(call.Expression())
	if replacement == "" || !collections.IsStandardArrayCall(call, context.Checker) || !ast.IsPropertyAccessExpression(callee) {
		return
	}
	for _, parameter := range tsx.Parameters(predicate) {
		if parameter.Initializer() != nil || !ast.IsIdentifier(parameter.Name()) {
			return
		}
	}
	condition := tsx.Unreparse(predicate.Body())
	if ast.IsBlock(condition) {
		statements := tsx.Statements(condition)
		if len(statements) != 1 || !ast.IsReturnStatement(statements[0]) || statements[0].Expression() == nil {
			return
		}
		condition = tsx.Unreparse(statements[0].Expression())
	}
	if simpleTest(condition, context) {
		context.Report(callee.Name(), "filter-for-existence",
			"filter() scans every element and allocates all matches only for an existence check. Use `"+replacement+"` with the same predicate; it stops at the first match, provided the predicate has no side effects.", "", nil)
	}
}
