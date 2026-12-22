// Port of lib/performance/async/request-number-check.ts.
// request-number-unvalidated: a number parsed from request input reaches a query or calculation unchecked.
package asyncasync

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const numberRule = "request-number-unvalidated"

const numberMessage = "This number is parsed from request input and used without a check, so `abc` becomes `NaN` and a huge or negative value passes straight through to the query or calculation. Check `Number.isFinite` (or `Number.isInteger`) and the allowed range before using it, or validate the input with a schema."

var numberParsers = jskit.SetOf("Number", "parseInt", "parseFloat", "Number.parseInt", "Number.parseFloat")
var numberChecks = jskit.SetOf(
	"isNaN",
	"isFinite",
	"Number.isNaN",
	"Number.isFinite",
	"Number.isInteger",
	"Number.isSafeInteger",
	"Math.min",
	"Math.max",
)
var clampCall = jsre.MustCompile(`clamp`, "i")
var sinkMethods = jskit.SetOf("slice", "splice", "limit", "skip", "take", "offset", "at", "repeat", "fill")
var sinkProperties = jskit.SetOf("limit", "skip", "take", "offset", "first", "last", "top", "perPage", "pageSize")
var queryMethods = jsre.MustCompile(`^(?:find\w*|query|execute|raw|where\w*|update\w*|delete\w*|destroy|count|aggregate|paginate|get(?:By\w*)?|select\w*|insert\w*|upsert|create\w*)$`, "")

func isComparisonOperator(kind ast.Kind) bool {
	return kind == ast.KindLessThanToken ||
		kind == ast.KindLessThanEqualsToken ||
		kind == ast.KindGreaterThanToken ||
		kind == ast.KindGreaterThanEqualsToken
}

func isArithmeticOperator(kind ast.Kind) bool {
	return kind == ast.KindPlusToken ||
		kind == ast.KindMinusToken ||
		kind == ast.KindAsteriskToken ||
		kind == ast.KindSlashToken ||
		kind == ast.KindPercentToken ||
		kind == ast.KindAsteriskAsteriskToken
}

func parsedInput(node *ast.Node) *ast.Node {
	if node.Kind == ast.KindCallExpression {
		sourceFile := ast.GetSourceFileOfNode(node)
		if numberParsers[tsx.Text(sourceFile, skipOuterExpressions(expressionOf(node)))] {
			return argumentAt(node, 0)
		}
	}
	if node.Kind == ast.KindPrefixUnaryExpression {
		prefix := node.AsPrefixUnaryExpression()
		operand := tsx.Unreparse(prefix.Operand)
		if prefix.Operator == ast.KindPlusToken && operand.Kind != ast.KindNumericLiteral {
			return operand
		}
	}
	return nil
}

// Nest `@Query('page', ParseIntPipe)` and DTO class parameters are validated before the handler
// runs.
func isValidatedParameter(parameter *ast.Node) bool {
	for _, modifier := range parameter.ModifierNodes() {
		if modifier.Kind == ast.KindDecorator && expressionOf(modifier).Kind == ast.KindCallExpression &&
			len(astkit.Arguments(expressionOf(modifier))) > 1 {
			return true
		}
	}
	declaredType := tsx.DeclaredType(parameter)
	return declaredType != nil && declaredType.Kind == ast.KindTypeReference
}

// Request reads that skipped validation: `@Query('page') page: string` counts, a DTO class
// parameter does not.
func rawRequestSource(handler model.FunctionWithBody) model.InputSourceOf[struct{}] {
	base := requestsql.RequestInputOf(handler)
	return func(parameter *ast.Node, node *ast.Node) (struct{}, model.InputSchema, bool) {
		if perfmisc.HasRequestDecorator(parameter) {
			return struct{}{}, model.InputSchema{}, !isValidatedParameter(parameter)
		}
		return base(parameter, node)
	}
}

func isRawRequestNumber(input *ast.Node, handler model.RequestHandlerFunction) bool {
	sources := requestsql.TraceInputs(input, handler, rawRequestSource(handler))
	if len(sources) == 0 {
		return false
	}
	for _, source := range sources {
		if source.Schema != nil {
			return false
		}
	}
	return true
}

// Walks up from a use of the number through wrappers; true when it lands in a query, a size call,
// an index or arithmetic whose result is kept.
func reachesSink(use *ast.Node) bool {
	child := use
	for parent := tsx.Parent(use); parent != nil; child, parent = parent, tsx.Parent(parent) {
		switch parent.Kind {
		case ast.KindParenthesizedExpression, ast.KindAsExpression, ast.KindNonNullExpression:
			continue
		case ast.KindElementAccessExpression:
			return tsx.Unreparse(parent.AsElementAccessExpression().ArgumentExpression) == child
		case ast.KindBinaryExpression:
			if isArithmeticOperator(parent.AsBinaryExpression().OperatorToken.Kind) {
				grandparent := tsx.Parent(parent)
				return grandparent == nil || grandparent.Kind != ast.KindExpressionStatement
			}
			return false
		case ast.KindPropertyAssignment, ast.KindShorthandPropertyAssignment:
			if name := parent.Name(); name.Kind == ast.KindIdentifier && sinkProperties[name.Text()] {
				return true
			}
			continue
		case ast.KindObjectLiteralExpression, ast.KindArrayLiteralExpression, ast.KindSpreadElement:
			continue
		case ast.KindCallExpression:
			isArgument := false
			for _, argument := range astkit.Arguments(parent) {
				if argument == child {
					isArgument = true
					break
				}
			}
			if !isArgument {
				return false
			}
			name, _ := coresyntaxast.CalleeName(parent, nil)
			return sinkMethods[name] ||
				(expressionOf(parent).Kind == ast.KindPropertyAccessExpression && queryMethods.Test(name))
		}
		return false
	}
	return false
}

func isGuardOf(node *ast.Node, name string) bool {
	mentions := func(expression *ast.Node) bool {
		found := false
		perfmisc.ForEachInScope(expression, func(child *ast.Node) {
			if child.Kind == ast.KindIdentifier && child.Text() == name {
				found = true
			}
		})
		return found
	}
	switch node.Kind {
	case ast.KindCallExpression:
		text := tsx.Text(ast.GetSourceFileOfNode(node), skipOuterExpressions(expressionOf(node)))
		if !(numberChecks[text] || clampCall.Test(text)) {
			return false
		}
		for _, argument := range astkit.Arguments(node) {
			if mentions(argument) {
				return true
			}
		}
		return false
	case ast.KindBinaryExpression:
		binary := node.AsBinaryExpression()
		kind := binary.OperatorToken.Kind
		left := tsx.Unreparse(binary.Left)
		isAssignment := kind == ast.KindEqualsToken && left.Kind == ast.KindIdentifier && left.Text() == name
		return isAssignment ||
			(isComparisonOperator(kind) && (mentions(binary.Left) || mentions(binary.Right)))
	}
	// `if (!page) ...` rejects NaN as well as 0.
	if node.Kind == ast.KindPrefixUnaryExpression {
		prefix := node.AsPrefixUnaryExpression()
		operand := tsx.Unreparse(prefix.Operand)
		return prefix.Operator == ast.KindExclamationToken && operand.Kind == ast.KindIdentifier && operand.Text() == name
	}
	return false
}

func namedResultReachesSink(declaration *ast.Node) bool {
	declaredName := declaration.Name()
	if declaredName.Kind != ast.KindIdentifier {
		return false
	}
	name := declaredName.Text()
	scope := perfmisc.FunctionBody(declaration)
	var firstSink *ast.Node
	perfmisc.ForEachInScope(scope, func(node *ast.Node) {
		isUse := node.Kind == ast.KindIdentifier && node.Text() == name && node != declaredName
		if isUse && node.Pos() > declaration.End() && reachesSink(node) && (firstSink == nil || node.Pos() < firstSink.Pos()) {
			firstSink = node
		}
	})
	if firstSink == nil {
		return false
	}
	sinkPosition := firstSink.Pos()
	guarded := false
	perfmisc.ForEachInScope(scope, func(node *ast.Node) {
		if !guarded && node.Pos() > declaration.End() && node.Pos() < sinkPosition && isGuardOf(node, name) {
			guarded = true
		}
	})
	return !guarded
}

// CheckRequestNumber is checkRequestNumber (node: CallExpression | PrefixUnaryExpression).
func CheckRequestNumber(node *ast.Node, context *rule.Context) {
	input := parsedInput(node)
	if input == nil {
		return
	}
	handler := requestsources.EnclosingRequestHandler(node)
	if handler == nil || !isRawRequestNumber(input, handler) {
		return
	}
	outer := node
	for parent := tsx.Parent(outer); parent != nil && parent.Kind == ast.KindParenthesizedExpression; parent = tsx.Parent(outer) {
		outer = parent
	}
	parent := tsx.Parent(outer)
	// `Number(x) || 1` replaces NaN with the fallback.
	if parent.Kind == ast.KindBinaryExpression && parent.AsBinaryExpression().OperatorToken.Kind == ast.KindBarBarToken {
		return
	}
	declared := parent.Kind == ast.KindVariableDeclaration && tsx.Unreparse(parent.Initializer()) == outer &&
		parent.Name().Kind == ast.KindIdentifier
	var unchecked bool
	if declared {
		unchecked = namedResultReachesSink(parent)
	} else {
		unchecked = reachesSink(outer)
	}
	if !unchecked {
		return
	}
	context.Report(node, numberRule, numberMessage, "", nil)
}
