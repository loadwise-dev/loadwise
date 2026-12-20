// Port of lib/performance/types/repeat-owner.ts.
package model

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

// RepeatOwner is the loop or iteration callback that runs a node once per item: an IterationStatement,
// FunctionExpression, ArrowFunction or MethodDeclaration node. `findRepeatOwner` yields nil when nothing repeats the
// node; the Prisma rule also treats a callback on an untyped receiver, which may be a method, as an owner.
type RepeatOwner = *ast.Node
