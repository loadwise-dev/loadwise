// Port of lib/security/taint/limits.ts.
package taintpath

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
)

// Taint analysis stops at fixed depth and size limits rather than guessing. Each stop is counted per
// program so a scan can say once that findings through deeper or larger code may be missing.

// TaintLimitKind is the TS type of the same name.
type TaintLimitKind string

const (
	TaintLimitCallDepth   TaintLimitKind = "callDepth"
	TaintLimitHelperSize  TaintLimitKind = "helperSize"
	TaintLimitCallSiteCap TaintLimitKind = "callSiteCap"
)

// TaintLimitTotals is `Record<TaintLimitKind, number>`.
type TaintLimitTotals struct {
	CallDepth   int
	HelperSize  int
	CallSiteCap int
}

// taintLimitHits is `Record<TaintLimitKind, Set<Node>>`: the nodes each limit was reached at, for one program.
type taintLimitHits struct {
	callDepth   map[*ast.Node]bool
	helperSize  map[*ast.Node]bool
	callSiteCap map[*ast.Node]bool
}

func (hits *taintLimitHits) nodes(kind TaintLimitKind) map[*ast.Node]bool {
	switch kind {
	case TaintLimitCallDepth:
		return hits.callDepth
	case TaintLimitHelperSize:
		return hits.helperSize
	default:
		return hits.callSiteCap
	}
}

func (totals *TaintLimitTotals) count(kind TaintLimitKind) *int {
	switch kind {
	case TaintLimitCallDepth:
		return &totals.CallDepth
	case TaintLimitHelperSize:
		return &totals.HelperSize
	default:
		return &totals.CallSiteCap
	}
}

var programLimitHits = rule.NewKey[*taintLimitHits]("taint.limit-hits")

func hitsOf(program *rule.Program) *taintLimitHits {
	return programLimitHits.InProgram(program, func() *taintLimitHits {
		return &taintLimitHits{
			callDepth:   map[*ast.Node]bool{},
			helperSize:  map[*ast.Node]bool{},
			callSiteCap: map[*ast.Node]bool{},
		}
	})
}

// RecordTaintLimit is recordTaintLimit.
func RecordTaintLimit(program *compiler.Program, kind TaintLimitKind, node *ast.Node) {
	hitsOf(rule.ProgramOf(program)).nodes(kind)[node] = true
}

var limitKinds = [...]TaintLimitKind{TaintLimitCallDepth, TaintLimitHelperSize, TaintLimitCallSiteCap}

// TaintLimitHits are the nodes a program reached each limit at, which outlive the program's state.
type TaintLimitHits struct {
	hits *taintLimitHits
}

// ProgramTaintHits are the limit hits of a program so far.
func ProgramTaintHits(program *rule.Program) TaintLimitHits {
	return TaintLimitHits{hitsOf(program)}
}

// ShardTaintTotals are the limits reached by a program whose files one or more shard programs analysed: a node that
// several shards reached a limit at is counted once.
func ShardTaintTotals(shards ...TaintLimitHits) (totals TaintLimitTotals, reached bool) {
	for _, kind := range limitKinds {
		if len(shards) == 1 {
			*totals.count(kind) = len(shards[0].hits.nodes(kind))
			continue
		}
		union := map[*ast.Node]bool{}
		for _, shard := range shards {
			for node := range shard.hits.nodes(kind) {
				union[node] = true
			}
		}
		*totals.count(kind) = len(union)
	}
	return totals, totals != TaintLimitTotals{}
}
