package corejsonworking

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Go-only helpers for the idioms of the TypeScript that have no function of their own there.

// unitID is the id of this unit in registry entries and NotPorted markers.
const unitID = "R-rel-core-json-working"

// firstDeclaration is `symbol?.declarations?.[0]`.
func firstDeclaration(symbol *ast.Symbol) *ast.Node {
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	return symbol.Declarations[0]
}

// firstArgument is `call.arguments?.[0]`; nil where it is undefined.
func firstArgument(call *ast.Node) *ast.Node {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return nil
	}
	return arguments[0]
}

// argumentAt is `call.arguments.at(index)` for a non-negative index.
func argumentAt(call *ast.Node, index int) *ast.Node {
	arguments := tsx.Arguments(call)
	if index >= len(arguments) {
		return nil
	}
	return arguments[index]
}

// unwrapped is unwrapExpression(node): nil stays nil.
func unwrapped(node *ast.Node) *ast.Node {
	return sharedmisc.UnwrapExpression(node)
}

// expressionOf is `node.expression` of a node whose slot TypeScript holds directly.
func expressionOf(node *ast.Node) *ast.Node {
	return tsx.Unreparse(node.Expression())
}

// isConstList is `(list.flags & ts.NodeFlags.BlockScoped) === ts.NodeFlags.Const`.
func isConstList(list *ast.Node) bool {
	return list.Flags&ast.NodeFlagsBlockScoped == ast.NodeFlagsConst
}

// isCheckerSymbolOf is `checker.getSymbolAtLocation(node)`.
func symbolAt(typeChecker *checker.Checker, node *ast.Node) *ast.Symbol {
	return typeChecker.GetSymbolAtLocation(node)
}

// indexOfNode is `list.indexOf(node)`.
func indexOfNode(list []*ast.Node, node *ast.Node) int {
	for index, member := range list {
		if member == node {
			return index
		}
	}
	return -1
}

// hasModifiers is `node.modifiers?.length`.
func hasModifiers(node *ast.Node) bool {
	modifiers := node.Modifiers()
	return modifiers != nil && len(modifiers.Nodes) > 0
}

// isFunctionLikeNode is ts.isFunctionLike.
func isFunctionLikeNode(node *ast.Node) bool {
	return ast.IsFunctionLike(node)
}

// startOf is node.getStart(): the position of the node's first token, in the node's own source file.
func startOf(node *ast.Node) int {
	return tsx.Start(ast.GetSourceFileOfNode(node), node)
}

// identifiersByName is a `Map<string, Identifier[]>` of the identifiers a file assigns to, in insertion order. Only
// lookups by name are made, so a Go map holds it.
type identifiersByName struct {
	byName map[string][]*ast.Node
}

func (identifiers *identifiersByName) add(identifier *ast.Node) {
	if identifiers.byName == nil {
		identifiers.byName = map[string][]*ast.Node{}
	}
	identifiers.byName[identifier.Text()] = append(identifiers.byName[identifier.Text()], identifier)
}

// named is `identifiers.get(name) ?? []`.
func (identifiers *identifiersByName) named(name string) []*ast.Node {
	return identifiers.byName[name]
}
