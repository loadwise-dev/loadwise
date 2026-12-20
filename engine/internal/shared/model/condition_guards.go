// Port of lib/security/types/condition-guards.ts.
package model

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

// SubjectTest says whether an expression is the value a guard protects, and nothing else.
type SubjectTest func(expression *ast.Node) bool

// EvidenceTest says whether a condition, taken as true or false, is evidence of the property a caller looks for.
type EvidenceTest func(condition *ast.Node, truth bool) bool
