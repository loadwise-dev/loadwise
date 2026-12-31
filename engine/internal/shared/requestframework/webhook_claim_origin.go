// Request-origin checks for webhook claim keys when no explicit request parameter symbol is known.
package requestframework

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/callsyntax"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// REQUEST_DATA_ACCESSORS are request methods that hand back inbound data unchanged. A call to any other
// method can generate a new value per delivery, so a field of its result cannot dedupe a redelivery.
// Read-only after initialisation.
var REQUEST_DATA_ACCESSORS = map[string]bool{
	"json":        true,
	"text":        true,
	"body":        true,
	"query":       true,
	"params":      true,
	"headers":     true,
	"arrayBuffer": true,
	"formData":    true,
}

// A parameter binding, including a destructured leaf such as `{ body }` in `({ body })`.
func parameterBinding(declaration *ast.Node) bool {
	if ast.IsParameterDeclaration(declaration) {
		return true
	}
	if ast.IsBindingElement(declaration) {
		return parameterBinding(declaration.Parent)
	}
	if ast.IsObjectBindingPattern(declaration) || ast.IsArrayBindingPattern(declaration) {
		return parameterBinding(declaration.Parent)
	}
	return false
}

func identifierDerivesFromRequest(expr *ast.Node, field *string, typeChecker *checker.Checker, visited map[*ast.Symbol]bool) bool {
	symbol := typeChecker.GetSymbolAtLocation(expr)
	if symbol == nil || visited[symbol] {
		return false
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil && len(symbol.Declarations) > 0 {
		declaration = symbol.Declarations[0]
	}
	if declaration == nil {
		return false
	}
	if parameterBinding(declaration) {
		return true
	}
	if ast.IsBindingElement(declaration) {
		var bound bool
		if declaration, field, bound = destructuredSource(declaration); !bound {
			return false
		}
	}
	if !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return false
	}
	if !coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) {
		return false
	}
	visited[symbol] = true
	return ClaimKeyDerivesFromRequest(declaration.Initializer(), field, typeChecker, visited)
}

// destructuredSource is the variable declaration a destructured element reads from, and the property it reads when it
// is bound directly. ok is false where a default could supply a new value on each delivery.
func destructuredSource(element *ast.Node) (declaration *ast.Node, field *string, ok bool) {
	declaration = element
	for ast.IsBindingElement(declaration) {
		if declaration.Initializer() != nil {
			return nil, nil, false
		}
		declaration = declaration.Parent.Parent
	}
	if element.Parent.Parent == declaration && ast.IsObjectBindingPattern(element.Parent) {
		property := element.PropertyName()
		if property == nil {
			property = element.Name()
		}
		if name, found := coresyntaxast.StaticPropertyName(property, nil); found {
			field = &name
		}
	}
	return declaration, field, true
}

func objectLiteralDerivesFromRequest(expr *ast.Node, field *string, typeChecker *checker.Checker, visited map[*ast.Symbol]bool) bool {
	if field == nil {
		return false
	}
	for _, property := range expr.Properties() {
		if ast.IsSpreadAssignment(property) {
			if ClaimKeyDerivesFromRequest(property.Expression(), nil, typeChecker, visited) {
				return true
			}
			continue
		}
		if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
			continue
		}
		name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if !ok || name != *field {
			continue
		}
		var value *ast.Node
		if ast.IsShorthandPropertyAssignment(property) {
			value = property.Name()
		} else {
			value = property.Initializer()
		}
		return ClaimKeyDerivesFromRequest(value, nil, typeChecker, visited)
	}
	return false
}

// ClaimKeyDerivesFromRequest ports claimKeyDerivesFromRequest. field is nil for the TS `undefined`;
// visited is the optional `visited` set (nil starts a fresh one).
//
// Without a request symbol there is no exact request read to verify against, so a claim key only has
// to derive from the inbound handler parameters. An object allocated in the handler is generated per
// delivery, so a field of it cannot dedupe a redelivery: `{ id: randomUUID() }` and `makeEvent()` stay
// unguarded, while `body.eventId` and `await request.json()` are still accepted.
func ClaimKeyDerivesFromRequest(node *ast.Node, field *string, checker *checker.Checker, visited map[*ast.Symbol]bool) bool {
	if visited == nil {
		visited = map[*ast.Symbol]bool{}
	}
	expr := callsyntax.SkipOuterExpressions(node)
	if ast.IsAwaitExpression(expr) {
		return ClaimKeyDerivesFromRequest(tsx.Unreparse(expr.Expression()), field, checker, visited)
	}
	if ast.IsIdentifier(expr) {
		return identifierDerivesFromRequest(expr, field, checker, visited)
	}
	if ast.IsObjectLiteralExpression(expr) {
		return objectLiteralDerivesFromRequest(expr, field, checker, visited)
	}
	if ast.IsPropertyAccessExpression(expr) || ast.IsElementAccessExpression(expr) {
		return ClaimKeyDerivesFromRequest(tsx.Unreparse(expr.Expression()), nil, checker, visited)
	}
	if ast.IsCallExpression(expr) {
		callee := PropertyAccessCallee(expr)
		return callee != nil &&
			REQUEST_DATA_ACCESSORS[callee.Name().Text()] &&
			ClaimKeyDerivesFromRequest(tsx.Unreparse(callee.Expression()), nil, checker, visited)
	}
	if ast.IsBinaryExpression(expr) &&
		(expr.AsBinaryExpression().OperatorToken.Kind == ast.KindQuestionQuestionToken ||
			expr.AsBinaryExpression().OperatorToken.Kind == ast.KindBarBarToken) {
		binary := expr.AsBinaryExpression()
		// Each fallback operand is its own claim key.
		return ClaimKeyDerivesFromRequest(binary.Left, field, checker, CopySymbolSet(visited)) &&
			ClaimKeyDerivesFromRequest(binary.Right, field, checker, CopySymbolSet(visited))
	}
	return false
}

// CopySymbolSet is `new Set(visited)`.
func CopySymbolSet(visited map[*ast.Symbol]bool) map[*ast.Symbol]bool {
	copied := make(map[*ast.Symbol]bool, len(visited))
	for symbol := range visited {
		copied[symbol] = true
	}
	return copied
}
