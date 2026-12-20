// Port of lib/performance/types/typeorm-save-shape.ts.
package model

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

type UpdateStepKind string

const (
	UpdateStepKindSet       UpdateStepKind = "set"
	UpdateStepKindIncrement UpdateStepKind = "increment"
	UpdateStepKindDecrement UpdateStepKind = "decrement"
)

// UpdateStep is one property write between a load and its save: `x.a = value`, `x.n += value`, `x.n -= value` or
// `x.n++`.
type UpdateStep struct {
	Statement *ast.Node
	Kind      UpdateStepKind
	// Access is a PropertyAccessExpression.
	Access *ast.Node
	Field  string
	// Value is nil when undefined.
	Value *ast.Node
}

// NullGuard is `if (!x) throw ...` or `if (!x) return ...` with nothing else.
type NullGuard struct {
	// Statement is an IfStatement.
	Statement *ast.Node
	Throws    bool
}

// IndexedNullGuard is a null guard together with its position among the statements.
type IndexedNullGuard struct {
	NullGuard
	Index int
}

// EntityLoad is `const x = await repo.findOne({ where: W })`.
type EntityLoad struct {
	// Statement is a VariableStatement and Declaration a VariableDeclaration.
	Statement   *ast.Node
	Declaration *ast.Node
	Method      string
	Where       *ast.Node
}

// LoadThenSaveShape is the syntactic shape of `load; assign...; await repo.save(x)` around a save call.
type LoadThenSaveShape struct {
	EntityLoad
	RepositoryText string
	Name           string
	// SaveStatement is an ExpressionStatement.
	SaveStatement *ast.Node
	SaveIndex     int
	LoadIndex     int
	Statements    []*ast.Node
	Steps         []UpdateStep
	Guards        []IndexedNullGuard
}
