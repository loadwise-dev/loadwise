package relcore

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

func PrimitiveValue(expression *ast.Node, checkerInstance *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(expression)
	return ast.IsStringLiteral(value) ||
		ast.IsNumericLiteral(value) ||
		ast.IsBigIntLiteral(value) ||
		ast.IsNoSubstitutionTemplateLiteral(value) ||
		value.Kind == ast.KindTrueKeyword ||
		value.Kind == ast.KindFalseKeyword ||
		value.Kind == ast.KindNullKeyword ||
		coresyntaxast.IsUnshadowedGlobal(value, "undefined", checkerInstance)
}

func initializedIdentifier(value *ast.Node, checkerInstance *checker.Checker) bool {
	if !ast.IsIdentifier(value) {
		return false
	}
	symbol := checkerInstance.GetSymbolAtLocation(value)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return false
	}
	declaration := symbol.ValueDeclaration
	if ast.IsVariableDeclaration(declaration) {
		return ast.IsCatchClause(declaration.Parent)
	}
	if !ast.IsParameterDeclaration(declaration) {
		return false
	}
	// 'body' in owner: a signature without a body property has no body either.
	owner := declaration.Parent
	body := owner.Body()
	return body != nil && value.Pos() >= body.Pos() && value.End() <= body.End()
}

// Error construction coerces its message to a string and can read properties on its options.
func EvaluatesSafely(expression *ast.Node, checkerInstance *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if PrimitiveValue(value, checkerInstance) || initializedIdentifier(value, checkerInstance) {
		return true
	}
	if !ast.IsNewExpression(value) || !coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(value.Expression()), "Error", checkerInstance) {
		return false
	}
	arguments := value.Arguments()
	if len(arguments) > 1 {
		return false
	}
	for _, argument := range arguments {
		if !PrimitiveValue(argument, checkerInstance) {
			return false
		}
	}
	return true
}

var promiseTimerModules = map[string]bool{"node:timers/promises": true, "timers/promises": true}

// A hoisted function can run before a preceding const is initialized.
// Follow only literal initializers in an enclosing statement list.
func numericDelayConstant(value *ast.Node, checkerInstance *checker.Checker) bool {
	symbol := checkerInstance.GetSymbolAtLocation(value)
	if symbol == nil || len(symbol.Declarations) != 1 {
		return false
	}
	declaration := symbol.Declarations[0]
	if !ast.IsVariableDeclaration(declaration) || !coresyntaxast.IsConstDeclaration(declaration) ||
		declaration.Initializer() == nil || !ast.IsNumericLiteral(sharedmisc.UnwrapExpression(declaration.Initializer())) {
		return false
	}
	statement := declaration.Parent.Parent
	if !ast.IsVariableStatement(statement) || statement.End() > value.Pos() ||
		(!ast.IsBlock(statement.Parent) && !ast.IsSourceFile(statement.Parent)) {
		return false
	}
	for parent := value.Parent; parent != nil && !ast.IsFunctionDeclaration(parent); parent = parent.Parent {
		if parent == statement.Parent {
			return true
		}
	}
	return false
}

// A numeric annotation does not prevent a parameter from receiving a string
// through a cast or reassignment. Addition can concatenate that string.
func numericDelay(expression *ast.Node, checkerInstance *checker.Checker) bool {
	pending := []*ast.Node{expression}
	var hasAddition, reliesOnType bool
	for len(pending) > 0 {
		item := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		value := sharedmisc.UnwrapExpression(item)
		if ast.IsNumericLiteral(value) {
			continue
		}
		if ast.IsIdentifier(value) {
			if numericDelayConstant(value, checkerInstance) {
				continue
			}
			if !initializedIdentifier(value, checkerInstance) || checkerInstance.GetTypeAtLocation(value).Flags()&checker.TypeFlagsNumberLike == 0 {
				return false
			}
			reliesOnType = true
			continue
		}
		if !ast.IsBinaryExpression(value) {
			return false
		}
		operator := value.AsBinaryExpression().OperatorToken.Kind
		if operator == ast.KindPlusToken {
			hasAddition = true
		} else if operator != ast.KindAsteriskToken {
			return false
		}
		pending = append(pending, value.AsBinaryExpression().Left, value.AsBinaryExpression().Right)
	}
	return !hasAddition || !reliesOnType
}

func harmlessDelayOptions(expression *ast.Node, checkerInstance *checker.Checker) bool {
	options := sharedmisc.UnwrapExpression(expression)
	if coresyntaxast.IsUnshadowedGlobal(options, "undefined", checkerInstance) {
		return true
	}
	if !ast.IsObjectLiteralExpression(options) {
		return false
	}
	for _, property := range options.Properties() {
		if !ast.IsPropertyAssignment(property) {
			return false
		}
		name := property.Name()
		if !ast.IsIdentifier(name) && !ast.IsStringLiteral(name) {
			return false
		}
		value := sharedmisc.UnwrapExpression(property.Initializer())
		var harmless bool
		if name.Text() == "ref" {
			harmless = value.Kind == ast.KindTrueKeyword || value.Kind == ast.KindFalseKeyword
		} else {
			harmless = name.Text() == "signal" && coresyntaxast.IsUnshadowedGlobal(value, "undefined", checkerInstance)
		}
		if !harmless {
			return false
		}
	}
	return true
}

// Timer delay validation and returned thenable adoption can reject before any later settlement.
func AwaitsPlainDelay(node *ast.Node, checkerInstance *checker.Checker) bool {
	call := sharedmisc.UnwrapExpression(node.Expression())
	if !ast.IsCallExpression(call) {
		return false
	}
	arguments := call.Arguments()
	if len(arguments) > 3 {
		return false
	}
	for _, argument := range arguments {
		if ast.IsSpreadElement(argument) {
			return false
		}
	}
	if awaitsProjectDelayHelper(call, checkerInstance, func(delay *ast.Node) bool { return SafeTimerDelay(delay, checkerInstance) }) {
		return true
	}
	imported := coresyntaxast.ImportedMember(call.Expression(), checkerInstance)
	if imported == nil || imported.Exported == nil || *imported.Exported != "setTimeout" || !promiseTimerModules[imported.Module] {
		return false
	}
	var delay, result, options *ast.Node
	if len(arguments) > 0 {
		delay = arguments[0]
	}
	if len(arguments) > 1 {
		result = arguments[1]
	}
	if len(arguments) > 2 {
		options = arguments[2]
	}
	return SafeTimerDelay(delay, checkerInstance) &&
		(result == nil || PrimitiveValue(result, checkerInstance)) &&
		(options == nil || harmlessDelayOptions(options, checkerInstance))
}

// SafeTimerDelay: expression is nil where the TS passes undefined.
func SafeTimerDelay(expression *ast.Node, checkerInstance *checker.Checker) bool {
	delay := sharedmisc.UnwrapExpression(expression)
	return delay == nil || coresyntaxast.IsUnshadowedGlobal(delay, "undefined", checkerInstance) || numericDelay(delay, checkerInstance)
}
