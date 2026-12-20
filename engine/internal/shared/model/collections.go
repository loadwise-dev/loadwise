// Port of lib/performance/types/collections.ts.
package model

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// WrittenBindings is what a loop or callback writes to the bindings it can reach, for proving a lookup array stays
// unchanged. Symbol keys may be nil (undefined in TypeScript).
type WrittenBindings struct {
	Mutated *jskit.Set[*ast.Symbol]
	// Passed is the earliest position at which a binding is handed to a callee that could change it.
	Passed *jskit.Map[*ast.Symbol, int]
	// Reassigned holds each reassigned binding and its only assignment target; nil once it is assigned more than once.
	Reassigned *jskit.Map[*ast.Symbol, *ast.Node]
	Aliases    *jskit.Set[string]
}

// BoundFunction maps an optional child expression to a number.
type BoundFunction func(child *ast.Node) int

// CallbackFunction is an ArrowFunction or FunctionExpression node.
type CallbackFunction = *ast.Node

// ReadonlyTuple is a TypeOperatorNode whose type is a TupleTypeNode.
type ReadonlyTuple = *ast.Node

// ConstantDeclaration is a VariableDeclaration with an initializer.
type ConstantDeclaration = *ast.Node

// IdentifierParameter is a ParameterDeclaration whose name is an Identifier.
type IdentifierParameter = *ast.Node

// UnchangedConstant is a const declaration nobody changes before the use, with the scope that holds it.
type UnchangedConstant struct {
	Binding  ConstantDeclaration
	Scope    *ast.Node
	Imported bool
}

// FindComparison is `find((item) => item.key === probe)`: the `===` comparison and the predicate's single item
// parameter.
type FindComparison struct {
	InnerBinding IdentifierParameter
	// Comparison is a BinaryExpression.
	Comparison *ast.Node
}

// FindKeySides are the item side, its key path after the parameter, and the probe of such a comparison.
type FindKeySides struct {
	Parameter IdentifierParameter
	// Item is a PropertyAccessExpression.
	Item  *ast.Node
	Path  string
	Probe *ast.Node
}

// TypeWithProperties is a type that can list its properties (checker.Checker.GetPropertiesOfType).
type TypeWithProperties = *checker.Type

// ObjectAssignCopy is a copy of an accumulator target that adds properties through Object.assign.
type ObjectAssignCopy struct {
	Copied     *ast.Node
	Properties []*ast.Node
}

// FindDetails is `{ narrowsFindResult: true } | { findLookup: FindLookupFacts }`: exactly one member is set.
type FindDetails struct {
	NarrowsFindResult bool
	FindLookup        *FindLookupFacts
}
