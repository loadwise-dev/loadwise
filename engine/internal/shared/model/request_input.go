// Port of lib/performance/types/request-input.ts.
package model

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

// InputSource is a request field a value is computed from: the field's name, where it is read, and the schema validating
// it.
type InputSource struct {
	// Name is nil when undefined.
	Name        *string
	TracedNodes []*ast.Node
	Node        *ast.Node
	// Schema is nil when undefined.
	Schema *ast.Node
}

// InputSchema is what a source callback adds to a parameter it accepts, next to the schema that validates it.
type InputSchema struct {
	Schema *ast.Node
}

// InputSourceOf says whether reading `node` off a parameter counts as an input, and which schema validates it. Extra
// carries what a caller wants to know about the parameter, such as its position; it comes back on every traced source.
// ok is false when the read is not an input (undefined in TypeScript).
type InputSourceOf[Extra any] func(parameter *ast.Node, node *ast.Node) (extra Extra, schema InputSchema, ok bool)
