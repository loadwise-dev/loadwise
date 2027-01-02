package model

import "github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"

// FunctionWithBody is a function the project defines, with a body to read: a FunctionLikeDeclaration node whose
// body is set.
type FunctionWithBody = *ast.Node

type ValidationKind string

const (
	ValidationKindURL  ValidationKind = "url"
	ValidationKindPath ValidationKind = "path"
	ValidationKindID   ValidationKind = "id"
)

// ValidationMode is how a function validates its argument: 'throws' returns only for a valid one, 'boolean' returns
// true only for a valid one, 'returns' hands back the validated argument or a value derived from it.
type ValidationMode string

const (
	ValidationModeThrows  ValidationMode = "throws"
	ValidationModeBoolean ValidationMode = "boolean"
	ValidationModeReturns ValidationMode = "returns"
)

type Validation struct {
	ParameterIndex int
	Kind           ValidationKind
	Mode           ValidationMode
}

type EffectSite struct {
	File   string
	Line   int
	Column int
}

type QueryAccess uint8

const (
	QueryUnknown QueryAccess = iota
	QueryRead
	QueryWrite
)

// QueryBehavior describes a recognized operation if reached. It does not
// imply that control reaches it on every path.
type QueryBehavior struct {
	Access QueryAccess
	// IDParameter is the exact parameter declaration used as where.id in
	// a direct lookup. Never substitute a wrapper's parameter by position.
	IDParameter *ast.Node
}

// QueryFact is a database, cache, queue or HTTP call a function makes.
type QueryFact struct {
	QueryBehavior
	EffectSite
	Kind   string
	Family string
	Label  string
}

// BlockingFact is a call that blocks the event loop.
type BlockingFact struct {
	EffectSite
	Kind  string
	Label string
}

// Reached is an effect reached through project calls (TypeScript `Fact & { via: string[] }`, so its members live under Fact here); `Via` names the
// functions between the summarised one and the effect.
type Reached[Fact any] struct {
	Fact Fact
	Via  []string
}

type FunctionSummary struct {
	Declaration FunctionWithBody
	Queries     []Reached[QueryFact]
	Blocking    []Reached[BlockingFact]
	// Complete is false when the call depth bound left project functions that do work unvisited.
	Complete  bool
	Validates []Validation
	// MemberOnlyParameters are indexes of parameters for which the function returns a value other than null or
	// undefined only when the argument is a key of a collection built from data the caller does not supply.
	MemberOnlyParameters []int
}

// FunctionSummaries answers with nil where TypeScript returns undefined.
type FunctionSummaries interface {
	SummaryOf(declaration *ast.Node) *FunctionSummary
	SummaryOfCall(call *ast.Node) *FunctionSummary
	CalleeOf(call *ast.Node) FunctionWithBody
}
