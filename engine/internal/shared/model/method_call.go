// Port of lib/performance/types/method-call.ts.
package model

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

// MethodCall is a call written as `receiver.method(...)`: a CallExpression node whose expression is a
// PropertyAccessExpression.
type MethodCall = *ast.Node
