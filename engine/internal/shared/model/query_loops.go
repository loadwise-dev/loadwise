// Port of lib/performance/types/query-loops.ts.
package model

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

// QueryCall is a query: a CallExpression, or for a raw Prisma statement a TaggedTemplateExpression.
type QueryCall = *ast.Node

// PageScan is a loop that pages with no end condition of its own: `while (true)` (WhileStatement) or `for (;;)`
// (ForStatement).
type PageScan = *ast.Node

// LoopQueryOptions is what identifies the query and the loop it repeats in; the owner defaults to the nearest repeating
// loop.
type LoopQueryOptions struct {
	Family string
	Method string
	Owner  RepeatOwner
	// InsertRows is nil when undefined.
	InsertRows *ast.Node
}
