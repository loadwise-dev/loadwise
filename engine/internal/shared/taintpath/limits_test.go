package taintpath

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func limitHits(callDepth, helperSize []*ast.Node) TaintLimitHits {
	hits := &taintLimitHits{callDepth: map[*ast.Node]bool{}, helperSize: map[*ast.Node]bool{}, callSiteCap: map[*ast.Node]bool{}}
	for _, node := range callDepth {
		hits.callDepth[node] = true
	}
	for _, node := range helperSize {
		hits.helperSize[node] = true
	}
	return TaintLimitHits{hits}
}

func TestShardTaintTotalsCountsANodeOnce(test *testing.T) {
	first, second, third := &ast.Node{}, &ast.Node{}, &ast.Node{}
	totals, reached := ShardTaintTotals(
		limitHits([]*ast.Node{first, second}, nil),
		limitHits([]*ast.Node{second, third}, []*ast.Node{first}),
		limitHits(nil, []*ast.Node{first}),
	)
	if want := (TaintLimitTotals{CallDepth: 3, HelperSize: 1}); !reached || totals != want {
		test.Fatalf("totals %+v reached %v, want %+v", totals, reached, want)
	}
	if totals, reached := ShardTaintTotals(limitHits(nil, nil), limitHits(nil, nil)); reached || totals != (TaintLimitTotals{}) {
		test.Fatalf("no limit reached: %+v %v", totals, reached)
	}
}
