// Port of lib/security/project-model-mutations.ts.
//
// Whether a value a declared sanitizer or validator covered can have changed before the sink reads
// it. Coverage follows a binding back to where its value was made or checked, which holds only when
// nothing in between can put other data into it: a write to a field or an element, a method that
// changes its receiver, or handing the value to code that could do either. A use that is not
// recognised as a plain read counts as a change. A value whose type shows a primitive is exempt,
// since it cannot be changed in place.
package coreproject

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const primitiveFlags = checker.TypeFlagsStringLike |
	checker.TypeFlagsNumberLike |
	checker.TypeFlagsBooleanLike |
	checker.TypeFlagsBigIntLike |
	checker.TypeFlagsEnumLike |
	checker.TypeFlagsUndefined |
	checker.TypeFlagsNull

// String and array methods that return a result without changing their receiver. A method that
// hands out an element (`at`, `find`) is left out: the element can be a container changed later.
var readingMethods = map[string]bool{
	"charAt":        true,
	"concat":        true,
	"endsWith":      true,
	"includes":      true,
	"indexOf":       true,
	"join":          true,
	"lastIndexOf":   true,
	"localeCompare": true,
	"match":         true,
	"normalize":     true,
	"padEnd":        true,
	"padStart":      true,
	"replace":       true,
	"replaceAll":    true,
	"slice":         true,
	"split":         true,
	"startsWith":    true,
	"substring":     true,
	"toLowerCase":   true,
	"toString":      true,
	"toUpperCase":   true,
	"trim":          true,
	"trimEnd":       true,
	"trimStart":     true,
	"valueOf":       true,
}

// Operators whose result is a new primitive, whatever their operands hold.
var comparingOrJoiningOperators = tsx.NewKindSet(
	ast.KindPlusToken,
	ast.KindEqualsEqualsToken,
	ast.KindEqualsEqualsEqualsToken,
	ast.KindExclamationEqualsToken,
	ast.KindExclamationEqualsEqualsToken,
	ast.KindLessThanToken,
	ast.KindLessThanEqualsToken,
	ast.KindGreaterThanToken,
	ast.KindGreaterThanEqualsToken,
	ast.KindInKeyword,
	ast.KindInstanceOfKeyword,
)

// IsPrimitiveType is isPrimitiveType: a value of this type cannot be changed in place, so a later read sees what was
// made or checked.
func IsPrimitiveType(typeValue *checker.Type) bool {
	if typeValue.IsUnion() {
		members := typeValue.Types()
		return len(members) > 0 && !slices.ContainsFunc(members, func(member *checker.Type) bool { return !IsPrimitiveType(member) })
	}
	return typeValue.Flags()&primitiveFlags != 0
}

// ReadContext is the TS interface ReadContext.
type ReadContext struct {
	Checker *checker.Checker
	// IsDeclaredCall is a call to a declared sanitizer or validator, which reads its arguments.
	IsDeclaredCall func(call *ast.Node) bool
}

// Whether `node` spells a use of `symbol`. A name the checker cannot resolve counts as one.
func refersTo(node *ast.Node, symbol *ast.Symbol, typeChecker *checker.Checker) bool {
	parent := tsx.Parent(node)
	if ast.IsExportSpecifier(parent) {
		return true
	}
	isShorthand := ast.IsShorthandPropertyAssignment(parent)
	// A declaration's own name and the member half of `owner.member` name something else.
	if !isShorthand && parent.Name() == node {
		return false
	}
	var resolved *ast.Symbol
	if isShorthand {
		resolved = typeChecker.GetShorthandAssignmentValueSymbol(parent)
	} else {
		resolved = typeChecker.GetSymbolAtLocation(node)
	}
	return resolved == nil || resolved == symbol
}

func isTransparent(node *ast.Node) bool {
	return ast.IsParenthesizedExpression(node) ||
		ast.IsNonNullExpression(node) ||
		ast.IsAsExpression(node) ||
		ast.IsSatisfiesExpression(node) ||
		ast.IsAwaitExpression(node)
}

// accessedName is one entry of the TS `(string | undefined)[]`: Known is false for a computed member.
type accessedName struct {
	Text  string
	Known bool
}

// `reference.a[0].b`: the outermost access that starts at the reference, and the member names on
// the way. A computed member has no name.
func accessFrom(reference *ast.Node) (value *ast.Node, names []accessedName) {
	value = reference
	for {
		parent := tsx.Parent(value)
		if isTransparent(parent) {
			value = parent
		} else if ast.IsPropertyAccessExpression(parent) && tsx.Unreparse(parent.Expression()) == value {
			names = append(names, accessedName{Text: parent.Name().Text(), Known: true})
			value = parent
		} else if ast.IsElementAccessExpression(parent) && tsx.Unreparse(parent.Expression()) == value {
			key := securitybindings.StripExpression(parent.AsElementAccessExpression().ArgumentExpression)
			if ast.IsStringLiteralLike(key) || ast.IsNumericLiteral(key) {
				names = append(names, accessedName{Text: key.Text(), Known: true})
			} else {
				names = append(names, accessedName{})
			}
			value = parent
		} else {
			return value, names
		}
	}
}

func isProjectCall(call *ast.Node, typeChecker *checker.Checker) bool {
	declaration := astkit.ResolvedDeclaration(call, typeChecker)
	return declaration != nil && queryloopsguard.IsProjectSource(ast.GetSourceFileOfNode(declaration))
}

// The value ends in a new primitive or decides a branch, so nothing keeps hold of it.
func isConsumed(value *ast.Node) bool {
	parent := tsx.Parent(value)
	if ast.IsTemplateSpan(parent) || ast.IsTypeOfExpression(parent) {
		return true
	}
	if ast.IsPrefixUnaryExpression(parent) {
		return parent.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken
	}
	if ast.IsBinaryExpression(parent) {
		return comparingOrJoiningOperators.Has(parent.AsBinaryExpression().OperatorToken.Kind)
	}
	if ast.IsIfStatement(parent) {
		return parent.AsIfStatement().Expression == value
	}
	return ast.IsConditionalExpression(parent) && parent.AsConditionalExpression().Condition == value
}

// Whether one use of the binding leaves `path` under it as it was. A use of another field of the
// binding cannot reach the value, so it is not looked at further.
func isPlainRead(reference *ast.Node, memberPath []string, context ReadContext) bool {
	value, names := accessFrom(reference)
	parent := tsx.Parent(value)
	var call *ast.Node
	if ast.IsCallExpression(parent) && tsx.Unreparse(parent.Expression()) == value {
		call = parent
	}
	reached := names
	if call != nil {
		reached = names[:max(len(names)-1, 0)]
	}
	readsAnotherField := false
	for index, name := range reached {
		if index < len(memberPath) && name.Known && name.Text != memberPath[index] {
			readsAnotherField = true
			break
		}
	}
	if readsAnotherField {
		return true
	}
	if call != nil {
		lastName := ""
		if len(names) > 0 && names[len(names)-1].Known {
			lastName = names[len(names)-1].Text
		}
		return readingMethods[lastName] && !isProjectCall(call, context.Checker)
	}
	if ast.IsAssignmentTarget(value) || ast.IsDeleteExpression(parent) {
		return false
	}
	if IsPrimitiveType(context.Checker.GetTypeAtLocation(value)) || isConsumed(value) {
		return true
	}
	return ast.IsCallExpression(parent) && slices.Contains(tsx.Arguments(parent), value) && context.IsDeclaredCall(parent)
}

// IsOnlyRead is isOnlyRead: whether every other use of `root`, or of `path` under it, only reads the value, so that
// what the use at `root` sees is what its binding was given or what a validator checked. An exported binding can be
// changed from another file and never qualifies.
func IsOnlyRead(root *ast.Node, memberPath []string, context ReadContext) bool {
	symbol := context.Checker.GetSymbolAtLocation(root)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	var scope *ast.Node
	if declaration != nil {
		scope = tsx.FindAncestor(declaration, func(node *ast.Node) bool { return ast.IsFunctionLike(node) || ast.IsSourceFile(node) })
	}
	if symbol == nil || declaration == nil || scope == nil {
		return false
	}
	isExported := ast.IsVariableDeclaration(declaration) && ast.GetCombinedModifierFlags(declaration)&ast.ModifierFlagsExport != 0
	if isExported {
		return false
	}
	var isChanged func(node *ast.Node) bool
	isChanged = func(node *ast.Node) bool {
		if !ast.IsIdentifier(node) {
			return tsx.ForEachChildUntil(node, isChanged)
		}
		isOtherUse := node != root && node.Text() == root.Text() && refersTo(node, symbol, context.Checker)
		return isOtherUse && !isPlainRead(node, memberPath, context)
	}
	return !isChanged(scope)
}
