// Port of lib/security/taint/limits.ts.
package taintpath

import (
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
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

// TaintLimitCoverage is the `coverage` object takeTaintLimitNote returns: status 'incomplete' plus the totals.
type TaintLimitCoverage struct {
	Status string
	TaintLimitTotals
}

// TaintLimitNote is the object takeTaintLimitNote returns.
type TaintLimitNote struct {
	Message  string
	Coverage TaintLimitCoverage
}

func limitMessage(kind TaintLimitKind, count int) string {
	switch kind {
	case TaintLimitCallDepth:
		return "stopped at the call-chain depth limit " + jskit.NumberToString(float64(count)) + " time" + pluralSuffix(count)
	case TaintLimitHelperSize:
		return "skipped " + jskit.NumberToString(float64(count)) + " helper function" + pluralSuffix(count) + " too long to summarize"
	default:
		return "capped the call sites examined for " + jskit.NumberToString(float64(count)) + " function" + pluralSuffix(count)
	}
}

func pluralSuffix(count int) string {
	if count == 1 {
		return ""
	}
	return "s"
}

// taintLimitHits is `Record<TaintLimitKind, Set<Node>>`: the nodes each limit was reached at, for one program.
type taintLimitHits struct {
	// generation is the store generation the sets belong to: WithTaintLimits starts a fresh store, which forgets them.
	generation  int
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

// taintLimitStore is the return type of createLimits: the totals every program of the scan adds to. The hits of each
// program live in the program's own state (one goroutine analyses a program).
type taintLimitStore struct {
	mutex         sync.Mutex
	generation    int
	pendingTotals TaintLimitTotals
}

func createLimits() *taintLimitStore {
	return &taintLimitStore{}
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

// The TS store is an AsyncLocalStorage, so each scan has its own; here it is scan state.
var (
	scanLimits       = rule.NewKey[*taintLimitStore]("taint.limits")
	programLimitHits = rule.NewKey[*taintLimitHits]("taint.limit-hits")
)

// currentLimits is `scanLimits.getStore() ?? standaloneLimits`: every Go run has a scan, so there is no standalone store.
func currentLimits(scan *rule.Scan) *taintLimitStore {
	return scanLimits.InScan(scan, createLimits)
}

// WithTaintLimits is withTaintLimits: runs scan with a fresh limit store and puts the previous counts back afterwards.
func WithTaintLimits[Result any](scanState *rule.Scan, scan func() Result) Result {
	store := currentLimits(scanState)
	store.mutex.Lock()
	previous := store.pendingTotals
	store.pendingTotals = TaintLimitTotals{}
	store.generation++
	store.mutex.Unlock()
	defer func() {
		store.mutex.Lock()
		store.pendingTotals = previous
		store.generation++
		store.mutex.Unlock()
	}()
	return scan()
}

func hitsOf(store *taintLimitStore, program *rule.Program) *taintLimitHits {
	store.mutex.Lock()
	generation := store.generation
	store.mutex.Unlock()
	hits := programLimitHits.InProgram(program, func() *taintLimitHits { return &taintLimitHits{generation: -1} })
	if hits.generation != generation {
		*hits = taintLimitHits{
			generation:  generation,
			callDepth:   map[*ast.Node]bool{},
			helperSize:  map[*ast.Node]bool{},
			callSiteCap: map[*ast.Node]bool{},
		}
	}
	return hits
}

// RecordTaintLimit is recordTaintLimit.
func RecordTaintLimit(program *compiler.Program, kind TaintLimitKind, node *ast.Node) {
	engineProgram := rule.ProgramOf(program)
	store := currentLimits(engineProgram.Scan)
	nodes := hitsOf(store, engineProgram).nodes(kind)
	if nodes[node] {
		return
	}
	nodes[node] = true
	store.mutex.Lock()
	defer store.mutex.Unlock()
	*store.pendingTotals.count(kind)++
}

var limitKinds = [...]TaintLimitKind{TaintLimitCallDepth, TaintLimitHelperSize, TaintLimitCallSiteCap}

func noteFor(totals TaintLimitTotals) (string, bool) {
	var details []string
	for _, kind := range limitKinds {
		if count := *totals.count(kind); count > 0 {
			details = append(details, limitMessage(kind, count))
		}
	}
	if len(details) == 0 {
		return "", false
	}
	return "Note: taint analysis " + strings.Join(details, ", ") + "; findings through deeper call chains or larger helpers may be missing.", true
}

// TakeTaintLimitNote is takeTaintLimitNote: the coverage note for every limit reached since the previous call (all
// programs of a workspace scan count), or nil when none was; the counts start over afterwards.
func TakeTaintLimitNote(scan *rule.Scan) *TaintLimitNote {
	store := currentLimits(scan)
	store.mutex.Lock()
	defer store.mutex.Unlock()
	message, reached := noteFor(store.pendingTotals)
	if !reached {
		return nil
	}
	coverage := TaintLimitCoverage{Status: "incomplete", TaintLimitTotals: store.pendingTotals}
	store.pendingTotals = TaintLimitTotals{}
	return &TaintLimitNote{Message: message, Coverage: coverage}
}

// ProgramTaintTotals is the `takeTaintLimitNote()?.coverage` totals of a program job in program-job.ts: the limits
// this program reached, each node counted once. reached is false when it reached none.
func ProgramTaintTotals(program *rule.Program) (totals TaintLimitTotals, reached bool) {
	return ShardTaintTotals(ProgramTaintHits(program))
}

// TaintLimitHits are the nodes a program reached each limit at, which outlive the program's state.
type TaintLimitHits struct {
	hits *taintLimitHits
}

// ProgramTaintHits are the limit hits of a program so far.
func ProgramTaintHits(program *rule.Program) TaintLimitHits {
	return TaintLimitHits{hitsOf(currentLimits(program.Scan), program)}
}

// ShardTaintTotals is ProgramTaintTotals of a program whose files several shard programs analysed: a node that more
// than one shard reached a limit at is counted once.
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

// AddTaintLimitTotals is addTaintLimitTotals: limits a program scanned on a worker thread reached, counted as if this
// thread had scanned it.
func AddTaintLimitTotals(scan *rule.Scan, totals TaintLimitTotals) {
	store := currentLimits(scan)
	store.mutex.Lock()
	defer store.mutex.Unlock()
	store.pendingTotals.CallDepth += totals.CallDepth
	store.pendingTotals.HelperSize += totals.HelperSize
	store.pendingTotals.CallSiteCap += totals.CallSiteCap
}
