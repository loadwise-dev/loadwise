// Port of lib/security/exposure/literals.ts.
package secexposure

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// NameText is nameText; ok is false when the TS returns undefined.
func NameText(name *ast.Node) (text string, ok bool) {
	if ast.IsIdentifier(name) || ast.IsStringLiteralLike(name) {
		return name.Text(), true
	}
	return "", false
}

// ObjectLiteralOf is objectLiteralOf: the object literal an options expression stands for: itself, or a `const` that
// holds one; nil is TS undefined. expression may be nil.
func ObjectLiteralOf(expression *ast.Node, checker *checker.Checker) *ast.Node {
	node := sharedmisc.UnwrapExpression(expression)
	if node == nil {
		return nil
	}
	if ast.IsObjectLiteralExpression(node) {
		return node
	}
	if !ast.IsIdentifier(node) {
		return nil
	}
	symbol := checker.GetSymbolAtLocation(node)
	if symbol == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	initializer := sharedmisc.UnwrapExpression(declaration.Initializer())
	if initializer != nil && ast.IsObjectLiteralExpression(initializer) {
		return initializer
	}
	return nil
}

// LiteralMemberValue is literalMemberValue. isLiteral false is TS undefined (the receiver is not a literal); isLiteral
// true with a nil value is TS null (its selected value is unknown).
func LiteralMemberValue(receiver *ast.Node, name string, checker *checker.Checker) (value *ast.Node, isLiteral bool) {
	literal := ObjectLiteralOf(receiver, checker)
	if literal == nil {
		return nil, false
	}
	property, unknown := coresyntaxast.EffectiveProperty(literal, name, &coresyntaxast.EffectivePropertyOptions{Checker: checker}, 0)
	if property == nil || unknown {
		return nil, true
	}
	if ast.IsPropertyAssignment(property) {
		return tsx.Unreparse(property.Initializer()), true
	}
	if ast.IsShorthandPropertyAssignment(property) {
		return property.Name(), true
	}
	return nil, true
}

// FoundProperty is the TS interface FoundProperty: Property is a PropertyAssignment or ShorthandPropertyAssignment;
// Value is the unwrapped initializer (or the shorthand name).
type FoundProperty struct {
	Property *ast.Node
	Value    *ast.Node
}

// LiteralsFindProperty is findProperty of literals.ts: { property, value } for the member name of an object literal;
// nil is TS undefined.
func LiteralsFindProperty(literal *ast.Node, name string) *FoundProperty {
	for _, property := range literal.Properties() {
		if ast.IsPropertyAssignment(property) {
			if key, ok := NameText(property.Name()); ok && key == name {
				return &FoundProperty{Property: property, Value: sharedmisc.UnwrapExpression(property.Initializer())}
			}
		}
		if ast.IsShorthandPropertyAssignment(property) && property.Name().Text() == name {
			return &FoundProperty{Property: property, Value: property.Name()}
		}
	}
	return nil
}

// EffectiveDataProperty is effectiveDataProperty. A nil property with unknown false is TS undefined (absent); a nil
// property with unknown true is TS null (the effective or inherited value is unknown).
func EffectiveDataProperty(literal *ast.Node, name string) (property *FoundProperty, unknown bool) {
	hasPrototypeInitializer := false
	properties := literal.Properties()
	for index := len(properties) - 1; index >= 0; index-- {
		current := properties[index]
		if ast.IsSpreadAssignment(current) || ast.IsComputedPropertyName(current.Name()) {
			return nil, true
		}
		key, hasKey := NameText(current.Name())
		if hasKey && key == "__proto__" && ast.IsPropertyAssignment(current) {
			hasPrototypeInitializer = true
		}
		if !hasKey || key != name {
			continue
		}
		if ast.IsPropertyAssignment(current) {
			return &FoundProperty{Property: current, Value: sharedmisc.UnwrapExpression(current.Initializer())}, false
		}
		if ast.IsShorthandPropertyAssignment(current) {
			return &FoundProperty{Property: current, Value: current.Name()}, false
		}
		return nil, true
	}
	if hasPrototypeInitializer {
		return nil, true
	}
	return nil, false
}

// IsFullyLiteral is isFullyLiteral: a spread or computed key means the literal does not state every option, so a
// missing one proves nothing.
func IsFullyLiteral(literal *ast.Node) bool {
	return !slices.ContainsFunc(literal.Properties(), func(property *ast.Node) bool {
		if ast.IsSpreadAssignment(property) {
			return true
		}
		name := property.Name()
		return name != nil && ast.IsComputedPropertyName(name)
	})
}

// IsTrue is isTrue; node may be nil.
func IsTrue(node *ast.Node) bool {
	return node != nil && node.Kind == ast.KindTrueKeyword
}

// IsFalse is isFalse; node may be nil.
func IsFalse(node *ast.Node) bool {
	return node != nil && node.Kind == ast.KindFalseKeyword
}

// ChainRootName is chainRootName: `res.status(500).json(...)` -> `res`; ok is false when the chain does not start at
// a plain identifier.
func ChainRootName(expression *ast.Node) (name string, ok bool) {
	node := sharedmisc.UnwrapExpression(expression)
	for node != nil && (ast.IsPropertyAccessExpression(node) || ast.IsCallExpression(node) || ast.IsElementAccessExpression(node)) {
		node = sharedmisc.UnwrapExpression(node.Expression())
	}
	if node != nil && ast.IsIdentifier(node) {
		return node.Text(), true
	}
	return "", false
}

// MethodName is methodName: the called method name of `receiver.method(...)`; ok is false when the TS returns
// undefined.
func MethodName(call *ast.Node) (name string, ok bool) {
	callee := sharedmisc.UnwrapExpression(call.Expression())
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text(), true
	}
	return "", false
}

// UnwrapAwaited is unwrapAwaited: parentheses, `as`, `!` and `await` removed. bindings.cjs offers the same, but its
// type-assertion check is missing from the native syntax, which would skip every file that reads it. Both TS
// overloads map here: a nil expression returns nil.
func UnwrapAwaited(expression *ast.Node) *ast.Node {
	if expression == nil {
		return nil
	}
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	for value != nil && ast.IsAwaitExpression(value) {
		value = ast.SkipOuterExpressions(value.Expression(), ast.OEKAll)
	}
	return value
}

// A spread's type is its element type, which says nothing about whether an element exists. Only a tuple with a
// required first element proves that.
func spreadMayPassNothing(value *ast.Node, typeChecker *checker.Checker) bool {
	valueType := typeChecker.GetTypeAtLocation(value.Expression())
	var first *ast.Symbol
	if checker.IsTupleType(valueType) {
		first = typeChecker.GetPropertyOfType(valueType, "0")
	}
	return first == nil || first.Flags&ast.SymbolFlagsOptional != 0
}

// firstArgumentCandidates yields, in order, each value that may be passed first: `f(...tags, value)` passes an
// element of `tags`, or `value` when `tags` is empty. Every candidate after the first is therefore conditional.
// Spread array and string literals are looked through; a non-empty string stands for its first character. filled is
// true once a position is certainly filled, including by a hole's `undefined`; stopped is true when yield asked to
// stop (the consumer of the TS generator left its loop).
func firstArgumentCandidates(elements []*ast.Node, typeChecker *checker.Checker, yield func(candidate *ast.Node) (stop bool)) (filled bool, stopped bool) {
	for _, element := range elements {
		element = tsx.Unreparse(element)
		if !ast.IsSpreadElement(element) {
			if !ast.IsOmittedExpression(element) && yield(element) {
				return false, true
			}
			return true, false
		}
		spread := UnwrapAwaited(tsx.Unreparse(element.Expression()))
		if ast.IsArrayLiteralExpression(spread) {
			nestedFilled, nestedStopped := firstArgumentCandidates(spread.Elements(), typeChecker, yield)
			if nestedStopped {
				return false, true
			}
			if nestedFilled {
				return true, false
			}
		} else if ast.IsStringLiteralLike(spread) {
			if spread.Text() == "" {
				continue
			}
			if yield(spread) {
				return false, true
			}
			return true, false
		} else {
			if yield(element) {
				return false, true
			}
			if !spreadMayPassNothing(element, typeChecker) {
				return true, false
			}
		}
	}
	return false, false
}

// AssessFirstArgument is assessFirstArgument: assesses what a call passes first, stopping at the first candidate
// assess has a result for (second result true). A result for a later candidate becomes conditionalResult, as that
// value is passed only when every spread before it is empty. ok is false when the TS returns undefined.
func AssessFirstArgument[Result any](call *ast.Node, checker *checker.Checker, assess func(value *ast.Node) (Result, bool), conditionalResult Result) (result Result, ok bool) {
	isFallback := false
	firstArgumentCandidates(tsx.Arguments(call), checker, func(candidate *ast.Node) bool {
		assessed, assessedOK := assess(candidate)
		if !assessedOK {
			isFallback = true
			return false
		}
		if isFallback {
			result = conditionalResult
		} else {
			result = assessed
		}
		ok = true
		return true
	})
	return result, ok
}

var nonProductionWhenTrue = []*jsre.Regexp{
	jsre.MustCompile(`NODE_ENV\s*(?:!==|!=)\s*['"]production['"]`, ""),
	jsre.MustCompile(`NODE_ENV\s*(?:===|==)\s*['"](?:development|dev|local|test)['"]`, ""),
	jsre.MustCompile(`(?<!!)\b(?:isDev|isDevelopment|isLocal|isTest)\b`, ""),
	jsre.MustCompile(`!\s*(?:isProd|isProduction)\b`, ""),
}
var nonProductionWhenFalse = []*jsre.Regexp{
	jsre.MustCompile(`NODE_ENV\s*(?:===|==)\s*['"]production['"]`, ""),
	jsre.MustCompile(`(?<!!)\b(?:isProd|isProduction)\b`, ""),
	jsre.MustCompile(`!\s*(?:isDev|isDevelopment|isLocal|isTest)\b`, ""),
}

func matchesAny(patterns []*jsre.Regexp, text string) bool {
	return slices.ContainsFunc(patterns, func(pattern *jsre.Regexp) bool { return pattern.Test(text) })
}

// nodeText is node.getText(): the text from the node's first token, in the node's own source file.
func nodeText(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}

// EnclosingBranchKind is the `branch` of an EnclosingBranch.
type EnclosingBranchKind string

const (
	EnclosingBranchTrue  EnclosingBranchKind = "true"
	EnclosingBranchFalse EnclosingBranchKind = "false"
)

// EnclosingBranch is the TS interface EnclosingBranch: the conditions `node` runs under inside its function:
// `{ condition, branch }` for each enclosing if, ternary or `&&`, innermost first, where branch is 'true' or 'false'.
type EnclosingBranch struct {
	Condition *ast.Node
	Branch    EnclosingBranchKind
}

// EnclosingBranches is enclosingBranches (a generator in TS, materialised here): the conditions node runs under inside
// its function, innermost first.
func EnclosingBranches(node *ast.Node) []EnclosingBranch {
	var branches []EnclosingBranch
	for child, parent := node, node.Parent; parent != nil; child, parent = parent, parent.Parent {
		if ast.IsFunctionLike(parent) {
			return branches
		}
		var condition *ast.Node
		var branch EnclosingBranchKind
		switch {
		case ast.IsIfStatement(parent):
			ifStatement := parent.AsIfStatement()
			condition = ifStatement.Expression
			if child == ifStatement.ThenStatement {
				branch = EnclosingBranchTrue
			} else if child == ifStatement.ElseStatement {
				branch = EnclosingBranchFalse
			}
		case ast.IsConditionalExpression(parent):
			conditional := parent.AsConditionalExpression()
			condition = conditional.Condition
			if child == conditional.WhenTrue {
				branch = EnclosingBranchTrue
			} else if child == conditional.WhenFalse {
				branch = EnclosingBranchFalse
			}
		case ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken:
			binary := parent.AsBinaryExpression()
			condition = binary.Left
			if child == binary.Right {
				branch = EnclosingBranchTrue
			}
		}
		if branch != "" && condition != nil {
			branches = append(branches, EnclosingBranch{Condition: condition, Branch: branch})
		}
	}
	return branches
}

func alwaysExits(statement *ast.Node) bool {
	if ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement) {
		return true
	}
	if !ast.IsBlock(statement) {
		return false
	}
	statements := tsx.Statements(statement)
	return len(statements) > 0 && alwaysExits(statements[len(statements)-1])
}

// PrecedingExitGuards is precedingExitGuards (a generator in TS, materialised here): conditions of earlier
// `if (cond) return/throw;` guards in enclosing blocks, innermost first.
func PrecedingExitGuards(node *ast.Node) []*ast.Node {
	var guards []*ast.Node
	for child, parent := node, node.Parent; parent != nil; child, parent = parent, parent.Parent {
		if ast.IsFunctionLike(parent) {
			return guards
		}
		if !ast.IsBlock(parent) {
			continue
		}
		for _, statement := range tsx.Statements(parent) {
			if statement == child {
				break
			}
			if ast.IsIfStatement(statement) && statement.AsIfStatement().ElseStatement == nil && alwaysExits(statement.AsIfStatement().ThenStatement) {
				guards = append(guards, statement.AsIfStatement().Expression)
			}
		}
	}
	return guards
}

// UnderNonProductionGuard is underNonProductionGuard: true when node only runs outside production: inside the right
// branch of an environment check, or after an early-exit production guard.
func UnderNonProductionGuard(node *ast.Node) bool {
	for _, enclosing := range EnclosingBranches(node) {
		patterns := nonProductionWhenFalse
		if enclosing.Branch == EnclosingBranchTrue {
			patterns = nonProductionWhenTrue
		}
		if matchesAny(patterns, nodeText(enclosing.Condition)) {
			return true
		}
	}
	for _, condition := range PrecedingExitGuards(node) {
		if matchesAny(nonProductionWhenFalse, nodeText(condition)) {
			return true
		}
	}
	return false
}

// literalValueKey is the key of the Map in literalValues: a property name, or the property node itself when it has no
// static name.
type literalValueKey struct {
	name string
	node *ast.Node
}

type literalValueEntry struct {
	value   *ast.Node
	removed bool
}

// LiteralValues is literalValues: the values an object or array literal holds: property initializers, shorthand names
// and spread sources. Methods and accessors are code, not data, and array holes hold nothing.
func LiteralValues(node *ast.Node) []*ast.Node {
	if ast.IsArrayLiteralExpression(node) {
		values := []*ast.Node{}
		for _, element := range node.Elements() {
			element = tsx.Unreparse(element)
			if ast.IsOmittedExpression(element) {
				continue
			}
			if ast.IsSpreadElement(element) {
				values = append(values, tsx.Unreparse(element.Expression()))
			} else {
				values = append(values, element)
			}
		}
		return values
	}
	// Inline spreads copy properties in source order. Only the final value of each key survives. A JS Map keeps the
	// first insertion position when a key is set again, and a deleted key re-enters at the end.
	entries := []*literalValueEntry{}
	positions := map[literalValueKey]*literalValueEntry{}
	set := func(key literalValueKey, value *ast.Node) {
		if entry, exists := positions[key]; exists {
			entry.value = value
			return
		}
		entry := &literalValueEntry{value: value}
		positions[key] = entry
		entries = append(entries, entry)
	}
	remove := func(key literalValueKey) {
		if entry, exists := positions[key]; exists {
			entry.removed = true
			delete(positions, key)
		}
	}
	properties := node.Properties()
	pending := make([]*ast.Node, len(properties))
	for index, property := range properties {
		pending[len(properties)-1-index] = property
	}
	for len(pending) > 0 {
		property := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if ast.IsSpreadAssignment(property) {
			spread := sharedmisc.UnwrapExpression(property.Expression())
			if !ast.IsObjectLiteralExpression(spread) {
				set(literalValueKey{node: property}, tsx.Unreparse(property.Expression()))
				continue
			}
			spreadProperties := spread.Properties()
			for index := len(spreadProperties) - 1; index >= 0; index-- {
				pending = append(pending, spreadProperties[index])
			}
			continue
		}
		key := literalValueKey{node: property}
		if name, ok := coresyntaxast.StaticPropertyName(property.Name(), nil); ok {
			key = literalValueKey{name: name}
		}
		if ast.IsPropertyAssignment(property) {
			set(key, tsx.Unreparse(property.Initializer()))
		} else if ast.IsShorthandPropertyAssignment(property) {
			set(key, property.Name())
		} else {
			remove(key)
		}
	}
	values := []*ast.Node{}
	for _, entry := range entries {
		if !entry.removed {
			values = append(values, entry.value)
		}
	}
	return values
}
