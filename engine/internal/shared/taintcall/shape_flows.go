// Port of lib/security/taint/shape-flows.ts.
// Taint through local shapes that hide a plain assignment: elements appended to an array, getters
// and constructor-assigned fields, and values a nested function captured from its creator. Each
// resolves through the engine's own `resolve`, so sanitizers and pruned types apply unchanged.
package taintcall

import (
	"slices"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/queryloopsguard"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/securitybindings"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/taintpath"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

type shapeFlowContext struct {
	checker   *checker.Checker
	summaries model.TaintSummaries
	resolve   func(node *ast.Node, state model.TaintState) *model.TaintResult
	step      func(node *ast.Node) model.TraceStep
}

// ShapeFlows is the object createShapeFlows returns.
type ShapeFlows struct {
	// WithAppends: arrayValue is the optional last parameter (declaration.initializer when nil).
	WithAppends     func(initial *model.TaintResult, declaration *ast.Node, use *ast.Node, state model.TaintState, arrayValue *ast.Node) *model.TaintResult
	ResolveAccessor func(expression *ast.Node, state model.TaintState) *model.TaintResult
	ResolveCaptured func(call *ast.Node, fn *ast.Node, state model.TaintState) *model.TaintResult
}

// CreateShapeFlows builds the array-append, accessor and captured-closure resolvers. Fields of the TypeScript context
// object are checker, summaries, resolve and step.
func CreateShapeFlows(context shapeFlowContext) *ShapeFlows {
	typeChecker, summaries, resolve, step := context.checker, context.summaries, context.resolve, context.step

	// Pins `call` for `fn`'s parameters. When the nearest link for `fn` already pins that call, a new
	// link would decide nothing new, and a constructor that reads its own field (`this.value =
	// this.value`) would grow the chain on every re-entry, so the resolution cache never saw the
	// repeat and the analyzer recursed until the stack ran out. Reusing the chain lets the cache
	// stop the cycle. A farther link for the same call means re-entry through alternating calls
	// (`left.value` reading `right.value` and back), so the chain returns to that link.
	pin := func(fn *ast.Node, call *ast.Node, outer *model.TaintDefaultCall) *model.TaintDefaultCall {
		nearest := outer
		for nearest != nil && nearest.Fn != fn {
			nearest = nearest.Outer
		}
		if nearest != nil && nearest.Call == call {
			return outer
		}
		if nearest != nil {
			for link := nearest.Outer; link != nil; link = link.Outer {
				if link.Fn == fn && link.Call == call {
					return link
				}
			}
		}
		return &model.TaintDefaultCall{Fn: fn, Call: call, Outer: outer}
	}

	withStep := func(result *model.TaintResult, node *ast.Node) *model.TaintResult {
		if result == nil {
			return nil
		}
		stepped := *result
		stepped.Steps = append(slices.Clone(result.Steps), step(node))
		return &stepped
	}

	firstOf := func(nodes []*ast.Node, state model.TaintState, keepWhole bool) *model.TaintResult {
		for _, node := range nodes {
			result := taintpath.PartOf(resolve(node, state), keepWhole)
			if result != nil {
				return result
			}
		}
		return nil
	}

	// `const parts = []; parts.push(value)`: an element appended before the read.
	withAppends := func(initial *model.TaintResult, declaration *ast.Node, use *ast.Node, state model.TaintState, arrayValue *ast.Node) *model.TaintResult {
		if arrayValue == nil {
			arrayValue = declaration.Initializer()
		}
		if initial != nil {
			return initial
		}
		initializer := securitybindings.StripExpression(tsx.Unreparse(arrayValue))
		if initializer == nil || !ast.IsArrayLiteralExpression(initializer) {
			return nil
		}
		for _, call := range AppendsBefore(declaration, use, typeChecker, initializer) {
			appended := firstOf(tsx.Arguments(call), state, false)
			if appended != nil {
				return withStep(appended, call)
			}
		}
		return nil
	}

	resolveFieldInputs := func(inputs []FieldInput, instance *model.TaintInstance, state model.TaintState) *model.TaintResult {
		for _, input := range inputs {
			inner := state
			if input.InConstructor != nil {
				inner.Instance = instance
				// The outer pinned call keeps a closure creator's parameter reading its own call.
				inner.DefaultCall = pin(input.InConstructor, instance.Creation, state.DefaultCall)
			}
			result := taintpath.PartOf(resolve(input.Expression, inner), true)
			if result != nil {
				return result
			}
		}
		return nil
	}

	// A getter's return, or a field a constructor assigned, of an instance created in view. A getter
	// that traces to nothing leaves the read to the receiver's own fields.
	resolveAccessor := func(expression *ast.Node, state model.TaintState) *model.TaintResult {
		thisInputs := ThisFieldRead(expression, state.Instance, typeChecker)
		if thisInputs != nil && state.Instance != nil {
			return withStep(resolveFieldInputs(thisInputs, state.Instance, state), expression)
		}
		read := AccessorRead(expression, typeChecker)
		if read == nil {
			return nil
		}
		inner := state
		inner.Instance = read.Instance
		var result *model.TaintResult
		if read.Returned != nil {
			result = firstOf(read.Returned, inner, true)
		} else if read.Instance != nil {
			result = resolveFieldInputs(read.FieldInputs, read.Instance, inner)
		}
		return withStep(result, expression)
	}

	// `capture(input)()`, or `const read = capture(input); read()` through const aliases, when that
	// call runs `creator`.
	creatingCall := func(call *ast.Node, creator *ast.Node) *ast.Node {
		callee := securitybindings.StripExpression(tsx.Unreparse(call.Expression()))
		seen := map[*ast.Node]bool{}
		for callee != nil && ast.IsIdentifier(callee) {
			declaration := taintpath.DeclarationOf(callee, typeChecker)
			if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
				return nil
			}
			if seen[declaration] {
				return nil
			}
			seen[declaration] = true
			callee = securitybindings.StripExpression(tsx.Unreparse(declaration.Initializer()))
		}
		if callee != nil && ast.IsCallExpression(callee) && summaries.LocalCallee(callee) == creator {
			return callee
		}
		return nil
	}

	// `const read = capture(input); read()`: a nested function returns what it captured from the
	// function that created it. Its own parameters were covered by the return summary. When the call
	// that created it is in view, a creator parameter that reaches the return reads that call's
	// argument, as a return summary would, and other captured values resolve where they live. When
	// the closure is called outside its creator and that call is not in view, such a parameter could
	// only resolve through other calls, which created other closures, so the closure is left untraced.
	resolveCaptured := func(call *ast.Node, fn *ast.Node, state model.TaintState) *model.TaintResult {
		creator := tsx.FindAncestor(tsx.Parent(fn), ast.IsFunctionLike)
		if creator == nil {
			return nil
		}
		returned := queryloopsguard.ReturnedExpressions(fn)
		creation := creatingCall(call, creator)
		calledInside := ast.GetSourceFileOfNode(creator) == ast.GetSourceFileOfNode(call) &&
			creator.Pos() <= call.Pos() && call.End() <= creator.End()
		var parameterIndexes []int
		if !calledInside {
			for index := range tsx.Parameters(creator) {
				parameterIndexes = append(parameterIndexes, index)
			}
		}
		for _, index := range parameterIndexes {
			summary := model.TaintState{SinkKind: state.SinkKind, Hops: 0, Summary: &model.SummaryState{Fn: creator, Index: index}}
			reaches := false
			for _, node := range returned {
				if resolve(node, summary) != nil {
					reaches = true
					break
				}
			}
			if !reaches {
				continue
			}
			if creation == nil {
				return nil
			}
			creationArguments := tsx.Arguments(creation)
			argument := argumentAt(creationArguments, index)
			if argument == nil || slices.ContainsFunc(sliceTo(creationArguments, index+1), ast.IsSpreadElement) {
				continue
			}
			result := taintpath.PartOf(resolve(argument, state), true)
			if result != nil {
				return withStep(withStep(result, creation), call)
			}
		}
		captured := state
		captured.Closure = fn
		if creation != nil {
			captured.DefaultCall = pin(creator, creation, state.DefaultCall)
		}
		return withStep(firstOf(returned, captured, true), call)
	}

	return &ShapeFlows{WithAppends: withAppends, ResolveAccessor: resolveAccessor, ResolveCaptured: resolveCaptured}
}
