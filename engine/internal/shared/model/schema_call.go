// Port of lib/security/types/schema-call.ts.
package model

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

// SchemaCall is `schema.parse(input)` and friends: the schema, the input it checks, and the result field holding the
// parsed value.
type SchemaCall struct {
	Schema *ast.Node
	Input  *ast.Node
	// Wrapper is "" when undefined.
	Wrapper string
}
