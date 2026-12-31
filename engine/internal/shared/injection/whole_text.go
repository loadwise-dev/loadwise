package injection

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/seccore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taint"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// UntracedTextReason is shown with SQL text whose runtime parts are unknown but reach no request.
const UntracedTextReason = "No request value was traced into this SQL text; confirm every runtime part is a fixed or allowlisted fragment."

// The ways PlaceholderContext.WholeText reads SQL text beyond templates and `+`: `[...].join(' ')`, `text.concat(...)`,
// a choice between texts, `sql += ...`, and node-postgres's own identifier escaping.

// joinedPieces are the pieces of `[...].join(separator)` or `text.concat(...)`. ok is false for any other expression
// and for an array that may hold an element not seen here.
func joinedPieces(text *ast.Node, typeChecker *checker.Checker) (pieces []*ast.Node, ok bool) {
	if !ast.IsCallExpression(text) {
		return nil, false
	}
	receiver := ReceiverOf(text)
	if receiver == nil {
		return nil, false
	}
	switch MethodName(text) {
	case "concat":
		if typeChecker.GetTypeAtLocation(receiver).Flags()&checker.TypeFlagsStringLike == 0 {
			return nil, false
		}
		pieces = append([]*ast.Node{receiver}, tsx.Arguments(text)...)
	case "join":
		elements, known := knownElements(receiver, typeChecker)
		if !known {
			return nil, false
		}
		pieces = append(elements, tsx.Arguments(text)...)
	default:
		return nil, false
	}
	return pieces, allReadable(pieces)
}

// allReadable is false when a spread or a hole hides what the list holds.
func allReadable(pieces []*ast.Node) bool {
	for _, piece := range pieces {
		if ast.IsSpreadElement(piece) || ast.IsOmittedExpression(piece) {
			return false
		}
	}
	return true
}

// knownElements are the elements of an array literal, or of a local const array and everything pushed to it.
// `.filter(...)` only removes elements.
func knownElements(array *ast.Node, typeChecker *checker.Checker) (elements []*ast.Node, ok bool) {
	array = skipOuterExpressions(array)
	if ast.IsCallExpression(array) && MethodName(array) == "filter" {
		return knownElements(ReceiverOf(array), typeChecker)
	}
	if ast.IsArrayLiteralExpression(array) {
		return array.Elements(), true
	}
	if !ast.IsIdentifier(array) {
		return nil, false
	}
	symbol := typeChecker.GetSymbolAtLocation(array)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil, false
	}
	declaration := symbol.ValueDeclaration
	if !ast.IsVariableDeclaration(declaration) || !isConstDeclaration(declaration) || declaration.Initializer() == nil {
		return nil, false
	}
	initializer := skipOuterExpressions(declaration.Initializer())
	scope := enclosingScope(declaration)
	// A module-level array can be exported and filled in another file.
	if !ast.IsArrayLiteralExpression(initializer) || scope == nil || ast.IsSourceFile(scope) {
		return nil, false
	}
	elements = append([]*ast.Node{}, initializer.Elements()...)
	var hasUnknownUse func(node *ast.Node) bool
	hasUnknownUse = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && node != declaration.Name() && node.Text() == array.Text() && refersTo(node, symbol, typeChecker) {
			added, known := elementsAddedBy(node)
			if !known {
				return true
			}
			elements = append(elements, added...)
		}
		return tsx.ForEachChildUntil(node, hasUnknownUse)
	}
	if hasUnknownUse(scope) {
		return nil, false
	}
	return elements, true
}

func enclosingScope(declaration *ast.Node) *ast.Node {
	return tsx.FindAncestor(declaration, func(node *ast.Node) bool {
		return ast.IsFunctionLike(node) || ast.IsSourceFile(node)
	})
}

// refersTo also matches `{ where }`, whose name resolves to the property and not to the variable.
func refersTo(name *ast.Node, symbol *ast.Symbol, typeChecker *checker.Checker) bool {
	return ast.IsShorthandPropertyAssignment(tsx.Parent(name)) || typeChecker.GetSymbolAtLocation(name) == symbol
}

// elementsAddedBy is what one use of an array adds to it; known is false for a use that can add anything.
func elementsAddedBy(use *ast.Node) (added []*ast.Node, known bool) {
	access := tsx.Parent(use)
	if !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != use {
		return nil, false
	}
	switch access.Name().Text() {
	case "length":
		return nil, !isAssignmentTarget(access)
	case "join", "filter":
		return nil, true
	case "push", "unshift":
		if call := tsx.Parent(access); ast.IsCallExpression(call) && tsx.Unreparse(call.Expression()) == access {
			return tsx.Arguments(call), true
		}
	}
	return nil, false
}

// alternatives are the texts a conditional or a logical expression chooses from. `condition && text` gives the text or
// a falsy value, which writes nothing a request chooses.
func alternatives(text *ast.Node) []*ast.Node {
	if ast.IsConditionalExpression(text) {
		conditional := text.AsConditionalExpression()
		return []*ast.Node{tsx.Unreparse(conditional.WhenTrue), tsx.Unreparse(conditional.WhenFalse)}
	}
	if !ast.IsBinaryExpression(text) {
		return nil
	}
	binary := text.AsBinaryExpression()
	switch binary.OperatorToken.Kind {
	case ast.KindAmpersandAmpersandToken:
		return []*ast.Node{tsx.Unreparse(binary.Right)}
	case ast.KindBarBarToken, ast.KindQuestionQuestionToken:
		return []*ast.Node{tsx.Unreparse(binary.Left), tsx.Unreparse(binary.Right)}
	}
	return nil
}

// buildsText is isAssembled for every form WholeText reads.
func buildsText(node *ast.Node, context PlaceholderContext) bool {
	text := skipOuterExpressions(node)
	if isAssembled(text) {
		return true
	}
	if !context.WholeText {
		return false
	}
	if _, joined := joinedPieces(text, context.Checker); joined {
		return true
	}
	for _, alternative := range alternatives(text) {
		if buildsText(alternative, context) {
			return true
		}
	}
	return false
}

// isAppendedTo is true for a local variable with a `+=`.
func isAppendedTo(identifier *ast.Node, typeChecker *checker.Checker) bool {
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || symbol.ValueDeclaration == nil || !ast.IsVariableDeclaration(symbol.ValueDeclaration) {
		return false
	}
	scope := enclosingScope(symbol.ValueDeclaration)
	if scope == nil {
		return false
	}
	for _, assignment := range taint.AssignmentsTo(symbol.ValueDeclaration, scope, typeChecker) {
		if assignment.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusEqualsToken {
			return true
		}
	}
	return false
}

// piecesContext is the context for pieces written one after another: once one of them leaves a single quote open, the
// next can stand inside a string, where identifier escaping protects nothing.
func piecesContext(pieces []*ast.Node, context PlaceholderContext) PlaceholderContext {
	for _, piece := range pieces {
		if context.WholeText && seccore.IsInsideSingleQuotes(piece, nil, context.Checker) {
			context.insideQuotes = true
		}
	}
	return context
}

// operandContext is the context for one operand of assembled text.
func operandContext(text *ast.Node, operand *ast.Node, context PlaceholderContext) PlaceholderContext {
	if context.WholeText && seccore.IsInsideSingleQuotes(text, operand, context.Checker) {
		context.insideQuotes = true
	}
	return context
}

func isEscapedIdentifier(part *ast.Node, context PlaceholderContext) bool {
	return context.WholeText && !context.insideQuotes && seccore.IsPgEscapedIdentifier(part, context.Checker)
}

// isBeingRead is true for the variable whose values are being read, as in `sql = sql + ' limit 5'`.
func isBeingRead(part *ast.Node, context PlaceholderContext) bool {
	name := skipOuterExpressions(part)
	return len(context.reading) > 0 && ast.IsIdentifier(name) && context.reading[context.Checker.GetSymbolAtLocation(name)]
}

// readingVariable adds the variable to the ones being read, without changing the caller's set.
func readingVariable(identifier *ast.Node, context PlaceholderContext) PlaceholderContext {
	if !context.WholeText {
		return context
	}
	reading := map[*ast.Symbol]bool{context.Checker.GetSymbolAtLocation(identifier): true}
	for symbol := range context.reading {
		reading[symbol] = true
	}
	context.reading = reading
	return context
}
