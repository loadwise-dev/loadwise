// Port of lib/shared/analysis/function-summary-members.ts.
package queryloopsguard

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var requestParameterNames = map[string]bool{"req": true, "request": true, "ctx": true}

// Validators are short; a longer function is rarely a pure check and costs more to judge.
const maxValidatorStatements = 20

func memberOnlyParametersOf(fn model.FunctionWithBody, typeChecker *checker.Checker) []int {
	body := tsx.Unreparse(fn.Body())
	if !ast.IsBlock(body) || len(tsx.Statements(body)) > maxValidatorStatements {
		return []int{}
	}
	returns := ReturnStatements(fn)
	parameters := []int{}
	for parameterIndex, parameter := range tsx.Parameters(fn) {
		var symbol *ast.Symbol
		if ast.IsIdentifier(parameter.Name()) {
			symbol = typeChecker.GetSymbolAtLocation(parameter.Name())
		}
		if symbol == nil {
			continue
		}
		valued := 0
		keyed := true
		for _, statement := range returns {
			var leaves []*ast.Node
			if statement.Expression() != nil {
				leaves = valueLeaves(statement.Expression())
			}
			nullish := true
			for _, leaf := range leaves {
				if !isNullishValue(leaf) {
					nullish = false
					break
				}
			}
			if nullish {
				continue
			}
			if !taintpath.IsGuardedByCondition(statement, func(condition *ast.Node, truth bool) bool {
				return truth && isTrustedMembership(condition, symbol, fn, typeChecker)
			}) {
				keyed = false
				break
			}
			valued++
		}
		if !keyed {
			continue
		}
		if valued > 0 {
			parameters = append(parameters, parameterIndex)
		}
	}
	return parameters
}

func isNullishValue(node *ast.Node) bool {
	value := securitybindings.StripExpression(tsx.Unreparse(node))
	return value.Kind == ast.KindNullKeyword || ast.IsVoidExpression(value) ||
		(ast.IsIdentifier(value) && value.Text() == "undefined")
}

// `known.has(parameter)` where `known` is a const built-in Map or Set that the function builds from values it does not
// take from its caller, only ever reads, and checks against the unmodified parameter.
func isTrustedMembership(condition *ast.Node, parameter *ast.Symbol, fn model.FunctionWithBody, typeChecker *checker.Checker) bool {
	call := securitybindings.StripExpression(tsx.Unreparse(condition))
	if !ast.IsCallExpression(call) || len(tsx.Arguments(call)) != 1 {
		return false
	}
	callee := securitybindings.StripExpression(tsx.Unreparse(call.Expression()))
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "has" || call.AsCallExpression().QuestionDotToken != nil {
		return false
	}
	key := securitybindings.StripExpression(tsx.Arguments(call)[0])
	if !ast.IsIdentifier(key) || typeChecker.GetSymbolAtLocation(key) != parameter {
		return false
	}
	collection := securitybindings.StripExpression(tsx.Unreparse(callee.Expression()))
	if !ast.IsIdentifier(collection) {
		return false
	}
	collectionSymbol := typeChecker.GetSymbolAtLocation(collection)
	var declaration *ast.Node
	if collectionSymbol != nil {
		declaration = collectionSymbol.ValueDeclaration
	}
	if declaration == nil || !isConst(declaration) || tsx.FindAncestor(declaration, ast.IsFunctionLike) != fn {
		return false
	}
	return isBuiltInCollection(collection, typeChecker) &&
		!isReassigned(parameter, fn, typeChecker) &&
		!refersToCallerInput(declaration.Initializer(), fn, typeChecker, map[*ast.Node]bool{}) &&
		isOnlyRead(collectionSymbol, declaration, fn, typeChecker) &&
		!mentionsRequestObject(declaration.Initializer())
}

var builtInCollections = map[string]bool{"Set": true, "Map": true, "ReadonlySet": true, "ReadonlyMap": true}

// Only the standard library's `has` is known to answer for the entries the collection was built from.
func isBuiltInCollection(collection *ast.Node, typeChecker *checker.Checker) bool {
	collectionType := typeChecker.GetNonNullableType(typeChecker.GetTypeAtLocation(collection))
	symbol := collectionType.Symbol()
	if symbol == nil || !builtInCollections[symbol.Name] || len(symbol.Declarations) == 0 {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if !rule.IsDefaultLibrary(typeChecker, ast.GetSourceFileOfNode(declaration)) {
			return false
		}
	}
	return true
}

// A parameter is a caller value; a local is one when any value it was built from is, so aliases are followed. A local
// that is not const, or is used anywhere else and so could be filled there, counts as caller input.
func refersToCallerInput(node *ast.Node, fn model.FunctionWithBody, typeChecker *checker.Checker, visited map[*ast.Node]bool) bool {
	value := securitybindings.StripExpression(tsx.Unreparse(node))
	if value == nil {
		return false
	}
	if ast.IsIdentifier(value) {
		symbol := typeChecker.GetSymbolAtLocation(value)
		var declaration *ast.Node
		if symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		if declaration == nil {
			return false
		}
		if ast.IsParameterDeclaration(declaration) {
			return true
		}
		if !isWithin(declaration, fn) || visited[declaration] {
			return false
		}
		visited[declaration] = true
		if !isConst(declaration) {
			return ast.IsVariableDeclaration(declaration)
		}
		if usesOf(symbol, declaration, fn, typeChecker) > 1 {
			return true
		}
		return refersToCallerInput(declaration.Initializer(), fn, typeChecker, visited)
	}
	return tsx.ForEachChildUntil(value, func(child *ast.Node) bool {
		return refersToCallerInput(child, fn, typeChecker, visited)
	})
}

func isWithin(node *ast.Node, fn model.FunctionWithBody) bool {
	return node.Pos() >= fn.Pos() && node.End() <= fn.End() && ast.GetSourceFileOfNode(node) == ast.GetSourceFileOfNode(fn)
}

func mentionsRequestObject(node *ast.Node) bool {
	value := securitybindings.StripExpression(tsx.Unreparse(node))
	if value == nil {
		return false
	}
	if ast.IsIdentifier(value) {
		return requestParameterNames[value.Text()]
	}
	return tsx.ForEachChildUntil(value, mentionsRequestObject)
}

var readMethods = map[string]bool{"has": true, "get": true}

// Every use of the collection, nested callbacks included, is a `.has()` or `.get()` call: any other use could add
// entries, directly or through an alias the collection escapes to.
func isOnlyRead(collection *ast.Symbol, declaration *ast.Node, fn model.FunctionWithBody, typeChecker *checker.Checker) bool {
	return !someIdentifier(fn, func(identifier *ast.Node) bool {
		if tsx.Parent(identifier) == declaration || typeChecker.GetSymbolAtLocation(identifier) != collection {
			return false
		}
		access := tsx.Parent(identifier)
		return !(ast.IsPropertyAccessExpression(access) &&
			tsx.Unreparse(access.Expression()) == identifier &&
			readMethods[access.Name().Text()] &&
			ast.IsCallExpression(tsx.Parent(access)) &&
			tsx.Unreparse(tsx.Parent(access).Expression()) == access)
	})
}

// Checking a reassigned parameter proves nothing about the value the caller still holds.
func isReassigned(parameter *ast.Symbol, fn model.FunctionWithBody, typeChecker *checker.Checker) bool {
	return someIdentifier(fn, func(identifier *ast.Node) bool {
		return typeChecker.GetSymbolAtLocation(identifier) == parameter && isWriteTarget(identifier)
	})
}

func isWriteTarget(identifier *ast.Node) bool {
	target := identifier
	for {
		parent := tsx.Parent(target)
		if ast.IsParenthesizedExpression(parent) || ast.IsArrayLiteralExpression(parent) || ast.IsObjectLiteralExpression(parent) ||
			ast.IsShorthandPropertyAssignment(parent) ||
			(ast.IsPropertyAssignment(parent) && tsx.Unreparse(parent.Initializer()) == target) ||
			ast.IsSpreadElement(parent) || ast.IsSpreadAssignment(parent) {
			target = parent
			continue
		}
		break
	}
	parent := tsx.Parent(target)
	if ast.IsBinaryExpression(parent) {
		binary := parent.AsBinaryExpression()
		return tsx.Unreparse(binary.Left) == target &&
			binary.OperatorToken.Kind >= ast.KindFirstAssignment && binary.OperatorToken.Kind <= ast.KindLastAssignment
	}
	if ast.IsPrefixUnaryExpression(parent) {
		operator := parent.AsPrefixUnaryExpression().Operator
		return operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
	}
	if ast.IsPostfixUnaryExpression(parent) {
		operator := parent.AsPostfixUnaryExpression().Operator
		return operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
	}
	return (ast.IsForOfStatement(parent) || ast.IsForInStatement(parent)) && parent.Initializer() == target
}

func usesOf(symbol *ast.Symbol, declaration *ast.Node, fn model.FunctionWithBody, typeChecker *checker.Checker) int {
	uses := 0
	someIdentifier(fn, func(identifier *ast.Node) bool {
		if tsx.Parent(identifier) != declaration && typeChecker.GetSymbolAtLocation(identifier) == symbol {
			uses++
		}
		return false
	})
	return uses
}

// Visits every identifier in `fn`, nested functions included, until `match` returns true.
func someIdentifier(fn model.FunctionWithBody, match func(identifier *ast.Node) bool) bool {
	var walk func(node *ast.Node) bool
	walk = func(node *ast.Node) bool {
		if ast.IsIdentifier(node) && match(node) {
			return true
		}
		return tsx.ForEachChildUntil(node, walk)
	}
	return walk(tsx.Unreparse(fn.Body()))
}
