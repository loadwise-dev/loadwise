// Port of lib/performance/types/drizzle-query.ts.
package model

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

// DrizzleRoot is the `select` in `db.select()...`: the name at the start of a builder chain, inside the call that makes
// the builder. Its parent is a PropertyAccessExpression whose parent is a CallExpression.
type DrizzleRoot = *ast.Node

// DrizzleStep is one builder method call of a chain, such as `.where(...)`.
type DrizzleStep struct {
	Name string
	// Call is a CallExpression.
	Call *ast.Node
}

// DrizzleQuery is a Drizzle builder chain: its root, then the steps from the last call back towards the root.
type DrizzleQuery struct {
	Root            DrizzleRoot
	Steps           []DrizzleStep
	HasSetOperation bool
}
