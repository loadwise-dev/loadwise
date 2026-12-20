// Port of lib/security/taint/resolution-cache.ts.
package taintcall

import (
	"strconv"
	"strings"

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
	for _, blocker := range recorded.Values() {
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
			active = jskit.NewSet(recorded.Values()...)
		}
		active.Delete(blocker)
		for _, dependency := range inherited.Values() {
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

// CreateResolutionCache wraps evaluate in the cycle-aware cache. summaries is nil for the TypeScript default noSummaries.
func CreateResolutionCache(evaluate ResolveExpression, summaries *summaryState) ResolveExpression {
	if summaries == nil {
		summaries = noSummaries
	}
	incompleteEvents, summaryDepth, summaryEpoch := summaries.incompleteEvents, summaries.summaryDepth, summaries.summaryEpoch
	results := map[*ast.Node]map[string]*settledResult{}
	traversal := map[*ast.Node]map[string]*resolutionFrame{}
	var current *resolutionFrame
	generation := 0
	// Reusing a result that leaned on an unfinished summary makes the reader lean on it too.
	provisionalReuses := 0
	incompleteReads := func() int { return incompleteEvents() + provisionalReuses }
	objectIds := map[any]int{}
	nextObjectID := 1
	objectID := func(value any) string {
		id, known := objectIds[value]
		if !known {
			id = nextObjectID
			nextObjectID++
			objectIds[value] = id
		}
		return strconv.Itoa(id)
	}
	nodeID := func(node *ast.Node) string {
		if node == nil {
			return ""
		}
		return objectID(node)
	}
	// Every pinned call in the chain, since an outer one still decides its function's parameters.
	callChainID := func(pinned *model.TaintDefaultCall) string {
		var ids []string
		for link := pinned; link != nil; link = link.Outer {
			ids = append(ids, nodeID(link.Call))
		}
		return strings.Join(ids, ",")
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
		for _, blocker := range blockers.Values() {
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
	keepProvisional := func(frame *resolutionFrame, epochBefore int, byKey map[string]*resolutionFrame, key string) {
		if summaryEpoch() == epochBefore {
			frame.summaryEpoch = &epochBefore
		} else {
			delete(byKey, key)
		}
	}

	return func(expression *ast.Node, state model.TaintState) *model.TaintResult {
		summaryIndex := ""
		summaryFn := ""
		if state.Summary != nil {
			summaryIndex = strconv.Itoa(state.Summary.Index)
			summaryFn = nodeID(state.Summary.Fn)
		}
		parameterModel := ""
		if state.ParameterModel != nil {
			parameterModel = objectID(state.ParameterModel)
		}
		creation := ""
		if state.Instance != nil {
			creation = nodeID(state.Instance.Creation)
		}
		key := strings.Join([]string{
			string(state.SinkKind),
			strconv.Itoa(state.Hops),
			summaryFn,
			summaryIndex,
			callChainID(state.DefaultCall),
			creation,
			nodeID(state.Closure),
			parameterModel,
			strconv.Itoa(summaryDepth()),
		}, ":")
		if result, settled := results[expression][key]; settled {
			return result.value
		}
		byKey := traversal[expression]
		if byKey == nil {
			byKey = map[string]*resolutionFrame{}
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
				settled = map[string]*settledResult{}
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
			for _, blocker := range blockers.Values() {
				recordBlocker(outer, blocker)
			}
		}
		return value
	}
}
