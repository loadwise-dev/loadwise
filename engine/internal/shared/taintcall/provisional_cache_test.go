package taintcall

import (
	"slices"
	"strconv"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Cases of the TypeScript provisional cache tests: a clean result computed from an unfinished or depth-limited return
// summary is kept for one lookup and one summary state, never settled, and never allowed to hide a value.

var (
	sqlState = model.TaintState{SinkKind: model.SinkKindSQL}
	tainted  = &model.TaintResult{Taint: model.TaintKindScalar}
)

// fakeSummaries stands in for the return summaries: cut is one read of a summary that is not final.
type fakeSummaries struct {
	events, epoch int
}

func (f *fakeSummaries) cut() { f.events++ }

func (f *fakeSummaries) state() *summaryState {
	return &summaryState{
		incompleteEvents: func() int { return f.events },
		summaryDepth:     func() int { return 0 },
		summaryEpoch:     func() int { return f.epoch },
	}
}

func levelNodes(t *testing.T, size int) []*ast.Node {
	t.Helper()
	source := ""
	for index := range size {
		source += "level" + strconv.Itoa(index) + ";"
	}
	file, _, _ := buildProgram(t, source)
	return descendants(file, ast.KindIdentifier)
}

func TestProvisionalMissIsEvaluatedOncePerLookup(t *testing.T) {
	for _, size := range []int{8, 16, 32} {
		levels := levelNodes(t, size)
		summaries := &fakeSummaries{}
		evaluations := 0
		var resolve ResolveExpression
		resolve = CreateResolutionCache(func(expression *ast.Node, state model.TaintState) *model.TaintResult {
			evaluations++
			position := slices.Index(levels, expression)
			if position == 0 {
				summaries.cut()
				return nil
			}
			if found := resolve(levels[position-1], state); found != nil {
				return found
			}
			return resolve(levels[position-1], state)
		}, summaries.state())
		if resolve(levels[size-1], sqlState) != nil || evaluations != size {
			t.Errorf("%d levels took %d evaluations", size, evaluations)
		}
	}
}

func TestProvisionalMissIsEvaluatedAgainOnceTheSummaryStateChanges(t *testing.T) {
	levels := levelNodes(t, 3)
	leaf, reader, root := levels[0], levels[1], levels[2]
	summaries := &fakeSummaries{}
	leafEvaluations := 0
	var resolve ResolveExpression
	resolve = CreateResolutionCache(func(expression *ast.Node, state model.TaintState) *model.TaintResult {
		switch expression {
		case leaf:
			leafEvaluations++
			summaries.cut()
			if summaries.epoch > 0 {
				return tainted
			}
			return nil
		case reader:
			return resolve(leaf, state)
		}
		if resolve(reader, state) != nil {
			t.Error("the first read is a miss")
		}
		summaries.epoch++
		return resolve(reader, state)
	}, summaries.state())
	if resolve(root, sqlState) != tainted || leafEvaluations != 2 {
		t.Errorf("leaf evaluated %d times", leafEvaluations)
	}
}

func TestProvisionalMissEvaluatedWhileTheSummaryStateMovedIsNotKept(t *testing.T) {
	levels := levelNodes(t, 2)
	leaf, root := levels[0], levels[1]
	summaries := &fakeSummaries{}
	leafEvaluations := 0
	var resolve ResolveExpression
	resolve = CreateResolutionCache(func(expression *ast.Node, state model.TaintState) *model.TaintResult {
		if expression == leaf {
			leafEvaluations++
			summaries.cut()
			if leafEvaluations == 1 {
				summaries.epoch++
				return nil
			}
			return tainted
		}
		resolve(leaf, state)
		// Even back in the state the evaluation started in, its result mixed two states.
		summaries.epoch--
		return resolve(leaf, state)
	}, summaries.state())
	if resolve(root, sqlState) != tainted {
		t.Error("the leaf was kept")
	}
}

func TestProvisionalMissesAreNeverSettledAcrossLookups(t *testing.T) {
	levels := levelNodes(t, 3)
	leaf, reader, root := levels[0], levels[1], levels[2]
	summaries := &fakeSummaries{}
	flows := false
	evaluated := []*ast.Node{}
	var resolve ResolveExpression
	resolve = CreateResolutionCache(func(expression *ast.Node, state model.TaintState) *model.TaintResult {
		evaluated = append(evaluated, expression)
		switch expression {
		case root:
			if found := resolve(leaf, state); found != nil {
				return found
			}
			return resolve(reader, state)
		case reader:
			return resolve(leaf, state)
		}
		summaries.cut()
		if flows {
			return tainted
		}
		return nil
	}, summaries.state())
	if resolve(root, sqlState) != nil || !slices.Equal(evaluated, []*ast.Node{root, leaf, reader}) {
		t.Errorf("evaluated %d nodes", len(evaluated))
	}
	flows = true
	if resolve(reader, sqlState) != tainted || resolve(root, sqlState) != tainted {
		t.Error("a provisional miss was settled")
	}
}

func TestTaintedValueVoidsTheProvisionalMissesBeforeIt(t *testing.T) {
	levels := levelNodes(t, 3)
	leaf, source, root := levels[0], levels[1], levels[2]
	summaries := &fakeSummaries{}
	found := false
	var resolve ResolveExpression
	resolve = CreateResolutionCache(func(expression *ast.Node, state model.TaintState) *model.TaintResult {
		switch expression {
		case source:
			found = true
			return tainted
		case leaf:
			summaries.cut()
			if found {
				return tainted
			}
			return nil
		}
		resolve(leaf, state)
		resolve(source, state)
		return resolve(leaf, state)
	}, summaries.state())
	if resolve(root, sqlState) != tainted {
		t.Error("the miss before the value was reused")
	}
}
