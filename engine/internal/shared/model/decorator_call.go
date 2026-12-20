// Port of lib/performance/types/decorator-call.ts.
package model

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

// DecoratorCall is a decorator read as a call: `@Index('a')` or a bare `@Index`.
type DecoratorCall struct {
	Name string
	// Callee is an Identifier.
	Callee *ast.Node
	// Call is a CallExpression; nil for a bare `@Index`.
	Call *ast.Node
	Args []*ast.Node
}
