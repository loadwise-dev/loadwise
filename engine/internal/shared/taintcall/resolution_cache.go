package taintcall

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

type resolutionFrameKind int

const (
	framePending resolutionFrameKind = iota
	frameClean
	frameInvalid
)

type resolutionFrame struct {
	kind       resolutionFrameKind
	depth      int
	generation int
	// blockers is nil when undefined.
	blockers *jskit.Set[*resolutionFrame]
	// summaryEpoch is set on a clean result computed from an unfinished or depth-limited return summary: the summary
	// state it holds for. nil when undefined.
	summaryEpoch *int
}

func recordBlocker(frame *resolutionFrame, blocker *resolutionFrame) {
	// A dependency at this frame's own depth is a cycle internal to its resolution.
	if frame != nil && blocker.depth < frame.depth {
		if frame.blockers == nil {
			frame.blockers = jskit.NewSet[*resolutionFrame]()
		}
		frame.blockers.Add(blocker)
	}
}

// activeBlockers returns nil where the TypeScript returns undefined.
func activeBlockers(frame *resolutionFrame) *jskit.Set[*resolutionFrame] {
	recorded := frame.blockers
	if recorded == nil {
		return jskit.NewSet[*resolutionFrame]()
	}
	var active *jskit.Set[*resolutionFrame]
	for blocker := range recorded.All {
		if blocker.kind == framePending {
			continue
		}
		if blocker.kind == frameInvalid {
			return nil
		}
		// A clean completion can still depend on an older frame that has yet to finish.
		inherited := activeBlockers(blocker)
		if inherited == nil {
			return nil
		}
		if active == nil {
			active = jskit.NewSet[*resolutionFrame]()
			for dependency := range recorded.All {
				active.Add(dependency)
			}
		}
		active.Delete(blocker)
		for dependency := range inherited.All {
			active.Add(dependency)
		}
	}
	if active == nil {
		active = recorded
	}
	frame.blockers = active
	return frame.blockers
}

// ResolveExpression resolves an expression under a state.
type ResolveExpression func(expression *ast.Node, state model.TaintState) *model.TaintResult

// summaryState: incompleteEvents counts results computed from an unfinished return summary; a clean result seen
// while it moved may only be an artifact of that placeholder, so it is not stored. summaryDepth is
// the return summary nesting depth: a result found with more depth left must not answer a deeper
// lookup. summaryEpoch changes whenever a summary lookup could answer differently.
type summaryState struct {
	incompleteEvents func() int
	summaryDepth     func() int
	summaryEpoch     func() int
}

var noSummaries = &summaryState{
	incompleteEvents: func() int { return 0 },
	summaryDepth:     func() int { return 0 },
	summaryEpoch:     func() int { return 0 },
}

type settledResult struct {
	value *model.TaintResult
}

type resolutionKey struct {
	sinkKind       model.SinkKind
	hops           int
	summaryFn      *ast.Node
	summaryIndex   int
	hasSummary     bool
	callChain      int
	creation       *ast.Node
	closure        *ast.Node
	parameterModel *model.TaintParameterModel
	summaryDepth   int
	decoded        bool
}

type callChainKey struct {
	call  *ast.Node
	outer int
}

// CreateResolutionCache wraps evaluate in the cycle-aware cache. summaries is nil for the TypeScript default noSummaries.
func CreateResolutionCache(evaluate ResolveExpression, summaries *summaryState) ResolveExpression {
	if summaries == nil {
		summaries = noSummaries
	}
	incompleteEvents, summaryDepth, summaryEpoch := summaries.incompleteEvents, summaries.summaryDepth, summaries.summaryEpoch
	results := map[*ast.Node]map[resolutionKey]*settledResult{}
	traversal := map[*ast.Node]map[resolutionKey]*resolutionFrame{}
	var current *resolutionFrame
	generation := 0
	// Reusing a result that leaned on an unfinished summary makes the reader lean on it too.
	provisionalReuses := 0
	incompleteReads := func() int { return incompleteEvents() + provisionalReuses }
	callChains := map[callChainKey]int{}
	nextCallChainID := 1
	// Every pinned call in the chain, since an outer one still decides its function's parameters.
	var callChainID func(pinned *model.TaintDefaultCall) int
	callChainID = func(pinned *model.TaintDefaultCall) int {
		if pinned == nil {
			return 0
		}
		linkKey := callChainKey{call: pinned.Call, outer: callChainID(pinned.Outer)}
		id, known := callChains[linkKey]
		if !known {
			id = nextCallChainID
			nextCallChainID++
			callChains[linkKey] = id
		}
		return id
	}

	reuseMiss := func(cached *resolutionFrame) bool {
		if cached.kind == framePending {
			recordBlocker(current, cached)
			return true
		}
		if cached.kind != frameClean || cached.generation != generation {
			return false
		}
		provisional := cached.summaryEpoch != nil
		// Under another summary state the same lookup could find a value this one missed.
		if provisional && *cached.summaryEpoch != summaryEpoch() {
			return false
		}
		blockers := activeBlockers(cached)
		if blockers == nil {
			return false
		}
		for blocker := range blockers.All {
			recordBlocker(current, blocker)
		}
		if provisional {
			provisionalReuses++
		}
		return true
	}

	// A clean result computed from an unfinished summary is never settled. Within the lookup it is kept
	// for the summary state it was computed under, since recomputing it there walks the same path to
	// the same miss; dropping it instead re-walks every path to it, which is exponential in their depth.
	keepProvisional := func(frame *resolutionFrame, epochBefore int, byKey map[resolutionKey]*resolutionFrame, key resolutionKey) {
		if summaryEpoch() == epochBefore {
			frame.summaryEpoch = &epochBefore
		} else {
			delete(byKey, key)
		}
	}

	return func(expression *ast.Node, state model.TaintState) *model.TaintResult {
		key := resolutionKey{
			sinkKind:       state.SinkKind,
			hops:           state.Hops,
			callChain:      callChainID(state.DefaultCall),
			closure:        state.Closure,
			parameterModel: state.ParameterModel,
			summaryDepth:   summaryDepth(),
			decoded:        state.Decoded,
		}
		if state.Summary != nil {
			key.hasSummary = true
			key.summaryFn = state.Summary.Fn
			key.summaryIndex = state.Summary.Index
		}
		if state.Instance != nil {
			key.creation = state.Instance.Creation
		}
		if result, settled := results[expression][key]; settled {
			return result.value
		}
		byKey := traversal[expression]
		if byKey == nil {
			byKey = map[resolutionKey]*resolutionFrame{}
			traversal[expression] = byKey
		}
		if cached, seen := byKey[key]; seen && reuseMiss(cached) {
			return nil
		}

		outer := current
		depth := 0
		if outer != nil {
			depth = outer.depth + 1
		}
		frame := &resolutionFrame{kind: framePending, depth: depth, generation: generation}
		current = frame
		byKey[key] = frame
		incompleteBefore := incompleteReads()
		epochBefore := summaryEpoch()
		evaluated := false
		defer func() {
			if !evaluated {
				frame.kind = frameInvalid
				delete(byKey, key)
			}
			current = outer
			// A cycle miss is provisional, so its dependency frames live only for this lookup.
			if outer == nil {
				clear(traversal)
			}
		}()
		value := evaluate(expression, state)
		evaluated = true
		blockers := frame.blockers
		incomplete := incompleteReads() != incompleteBefore
		if value != nil {
			generation++
		}
		if value != nil || (blockers == nil && !incomplete) {
			settled := results[expression]
			if settled == nil {
				settled = map[resolutionKey]*settledResult{}
				results[expression] = settled
			}
			settled[key] = &settledResult{value: value}
		}
		// A value discovered during this evaluation may change a path that stopped at a cycle.
		if frame.generation == generation {
			frame.kind = frameClean
		} else {
			frame.kind = frameInvalid
		}
		if value == nil && incomplete {
			keepProvisional(frame, epochBefore, byKey, key)
		}
		if blockers != nil {
			for blocker := range blockers.All {
				recordBlocker(outer, blocker)
			}
		}
		return value
	}
}
