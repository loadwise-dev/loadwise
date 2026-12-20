package model

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

// MutationRule is MutationRule of lib/reliability/signal-mutation-lifecycle.ts, hoisted here because ReactiveTarget
// is read by the boundary helpers.
type MutationRule string

const (
	MutationRuleAngularSignalMutatedInPlace MutationRule = "angular-signal-mutated-in-place"
	MutationRuleLitStateMutatedInPlace      MutationRule = "lit-state-mutated-in-place"
	MutationRuleSolidSignalMutatedInPlace   MutationRule = "solid-signal-mutated-in-place"
)

// ReactiveTarget is ReactiveTarget of lib/reliability/signal-mutation-lifecycle.ts. Setter and Initial are nil when
// undefined.
type ReactiveTarget struct {
	RuleID MutationRule
	// Base is the signal getter call or Lit field the mutation reaches through, possibly below it: `items()[0].tags`.
	Base *ast.Node
	// Declaration is the declaration behind the signal or field, which a later write to it is matched against.
	Declaration *ast.Node
	// Setter is the declaration of the paired Solid setter.
	Setter *ast.Node
	// Initial is the value the signal or field starts with.
	Initial *ast.Node
}
