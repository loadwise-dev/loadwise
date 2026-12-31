package taintcall

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// First returns the first part of a resolved node. keepWhole is the optional third argument (false when omitted).
func First(nodes []*ast.Node, resolveNode ResolveNext, keepWhole bool) *model.TaintResult {
	for _, node := range nodes {
		result := taintpath.PartOf(resolveNode(node), keepWhole)
		if result != nil {
			return result
		}
	}
	return nil
}

// CallInputs is the object createCallInputs returns.
type CallInputs struct {
	MappedCapture      func(call *ast.Node, callee *ast.Node, state model.TaintState) *model.TaintResult
	ResolvePropagation func(call *ast.Node, callee *ast.Node, propagation model.Propagation, state model.TaintState) *model.TaintResult
	ReturnedArgument   func(call *ast.Node, fn *ast.Node, index int, state model.TaintState) *model.TaintResult
}

// copiedEntries is the value `Object.fromEntries(iterable)` reads: the entries of a container that has them.
func copiedEntries(iterable *model.TaintResult, node *ast.Node) *model.TaintResult {
	if iterable == nil || iterable.Container == nil || iterable.Container.Entries == nil {
		return iterable
	}
	copied := *iterable
	copied.Taint = iterable.Container.Entries.Taint
	copied.Container = nil
	copied.SourceNode = node
	return &copied
}

// argumentAt is `list[index]`: nil past the end.
func argumentAt(list []*ast.Node, index int) *ast.Node {
	if index < 0 || index >= len(list) {
		return nil
	}
	return list[index]
}

// sliceFrom is `list.slice(start)`.
func sliceFrom(list []*ast.Node, start int) []*ast.Node {
	if start >= len(list) {
		return nil
	}
	return list[start:]
}

// sliceTo is `list.slice(0, end)`.
func sliceTo(list []*ast.Node, end int) []*ast.Node {
	return list[:min(end, len(list))]
}

// CreateCallInputs builds the call-input resolvers for one checker.
func CreateCallInputs(
	typeChecker *checker.Checker,
	maxHops int,
	resolve func(node *ast.Node, state model.TaintState) *model.TaintResult,
) *CallInputs {
	returnedArgument := func(call *ast.Node, fn *ast.Node, index int, state model.TaintState) *model.TaintResult {
		parameter := tsx.Parameters(fn)[index]
		arguments := tsx.Arguments(call)
		argument := taintpath.ParameterInput(parameter, argumentAt(arguments, index), call, typeChecker)
		restParameter := parameter.AsParameterDeclaration().DotDotDotToken != nil
		if restParameter {
			fromRest := First(
				sliceFrom(arguments, index),
				func(node *ast.Node) *model.TaintResult {
					if node != nil && ast.IsSpreadElement(node) {
						return resolve(node.Expression(), state)
					}
					return resolve(node, state)
				},
				true,
			)
			if fromRest != nil {
				return fromRest
			}
		}
		if argument == nil || ast.IsSpreadElement(argument) || restParameter {
			var spread *ast.Node
			for _, candidate := range sliceTo(arguments, index+1) {
				if ast.IsSpreadElement(candidate) {
					spread = candidate
					break
				}
			}
			if spread != nil {
				fromSpread := taintpath.PartOf(resolve(spread.Expression(), state), true)
				if fromSpread != nil {
					return fromSpread
				}
			}
		}
		defaultsArgument := argument != nil && argument == tsx.Unreparse(parameter.Initializer())
		if defaultsArgument && state.Hops >= maxHops {
			return nil
		}
		if argument == nil {
			return nil
		}
		argumentState := state
		if defaultsArgument {
			argumentState.Hops = state.Hops + 1
			argumentState.DefaultCall = &model.TaintDefaultCall{Fn: fn, Call: call, Outer: state.DefaultCall}
		}
		return taintpath.PartOf(resolve(argument, argumentState), true)
	}

	// Mappers have a separate receiver rule. For reducers inspect the actual returned
	// element to distinguish projections from counts and constant results.
	mappedCapture := func(call *ast.Node, callee *ast.Node, state model.TaintState) *model.TaintResult {
		if !ast.IsPropertyAccessExpression(callee) {
			return nil
		}
		method := callee.Name().Text()
		if method != "map" && method != "flatMap" && method != "reduce" && method != "reduceRight" {
			return nil
		}
		callback := securitybindings.StripExpression(tsx.Unreparse(argumentAt(tsx.Arguments(call), 0)))
		if callback == nil || !(ast.IsArrowFunction(callback) || ast.IsFunctionExpression(callback)) {
			return nil
		}
		reducer := method == "reduce" || method == "reduceRight"
		callbackState := state
		if !reducer {
			callbackState.Closure = callback
		}
		return First(queryloopsguard.ReturnedExpressions(callback), func(node *ast.Node) *model.TaintResult {
			return resolve(node, callbackState)
		}, false)
	}

	resolvePropagation := func(call *ast.Node, callee *ast.Node, propagation model.Propagation, state model.TaintState) *model.TaintResult {
		from := propagation.From
		if taintpath.StringIsSafe(state.SinkKind) &&
			((propagation.Name != nil && *propagation.Name == "String") || (propagation.StringResult != nil && *propagation.StringResult)) {
			return nil
		}
		if propagation.Name != nil && *propagation.Name == "encodeURIComponent" &&
			(state.SinkKind == model.SinkKindURL || state.SinkKind == model.SinkKindRedirect || state.SinkKind == model.SinkKindHeader) {
			return nil
		}
		if propagation.Name != nil && decoders[*propagation.Name] {
			state.Decoded = true
		}
		arguments := tsx.Arguments(call)
		resolveInState := func(node *ast.Node) *model.TaintResult { return resolve(node, state) }
		if propagation.Name != nil && *propagation.Name == "fromEntries" {
			resolveInState = func(node *ast.Node) *model.TaintResult { return copiedEntries(resolve(node, state), node) }
		}
		if from == model.PropagationSourceReceiver {
			if !ast.IsPropertyAccessExpression(callee) {
				return nil
			}
			receiverResult := taintpath.PartOf(resolve(callee.Expression(), state), false)
			if receiverResult != nil {
				return receiverResult
			}
			if propagation.ArgumentSources != nil && propagation.ArgumentSources.All {
				return First(arguments, resolveInState, false)
			}
			if propagation.ArgumentSources != nil {
				argument := argumentAt(arguments, propagation.ArgumentSources.Index)
				if argument == nil {
					return nil
				}
				return taintpath.PartOf(resolve(argument, state), false)
			}
			return nil
		}
		keepWhole := from == model.PropagationSourceKeep || from == model.PropagationSourceKeepAny
		inputs := sliceTo(arguments, 1)
		if from == model.PropagationSourceAny || from == model.PropagationSourceKeepAny {
			inputs = arguments
		}
		return First(inputs, resolveInState, keepWhole)
	}

	return &CallInputs{MappedCapture: mappedCapture, ResolvePropagation: resolvePropagation, ReturnedArgument: returnedArgument}
}
