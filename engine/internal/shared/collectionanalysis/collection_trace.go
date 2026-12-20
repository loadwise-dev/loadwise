// Port of lib/performance/analysis/collection-trace.ts.
// Shared vocabulary of the collection-provenance trace: the result types, the size limits and the small
// helpers every classifier needs, kept apart from the recursive classifier so the helper modules can
// use them without importing it back.
package collectionanalysis

import (
	"math"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

type CollectionSize string

const (
	CollectionSizeLarge   CollectionSize = "large"
	CollectionSizeBounded CollectionSize = "bounded"
	CollectionSizeUnknown CollectionSize = "unknown"
)

// What a large collection was read from; database rows and request input are the proven N+1 sources.
// The empty value is the TS missing `source`.
type CollectionSource string

const (
	CollectionSourceDatabase     CollectionSource = "database"
	CollectionSourceRequest      CollectionSource = "request"
	CollectionSourceHTTPResponse CollectionSource = "http-response"
	CollectionSourceFile         CollectionSource = "file"
)

type CollectionProvenance struct {
	Size   CollectionSize
	Reason string
	Source CollectionSource
}

// A traced value: `response` marks HTTP response data, which only counts once a list property is read.
// A bounded value carries `count`, an upper bound on its entries, so sums and products stay honest;
// `selfReferences` counts how often an accumulator's own value is spread back into it, and `growthFactor`
// is how many times over such copies multiply everything the accumulator holds.
// Count and GrowthFactor are nil where the TS field is missing; SelfReferences 0 is missing.
type Traced struct {
	CollectionProvenance
	Response       bool
	Count          *float64
	SelfReferences float64
	GrowthFactor   *float64
}

type Trace struct {
	Context       *model.PerformanceRuleContext
	Steps         int
	HelperHops    int
	ParameterHops int
	Visiting      map[*ast.Node]bool
}

const SMALL_COLLECTION_LIMIT = 100
const BOUNDED_COLLECTION_REASON = "The collection is a small fixed set (at most 100 entries), so repeated work stays small."

// UNKNOWN is the shared "origin not traced" value; callers copy it and never modify it.
var UNKNOWN = Traced{CollectionProvenance: CollectionProvenance{Size: CollectionSizeUnknown, Reason: "origin not traced"}}

// sizeRank orders the sizes by how much repeated work they allow.
func sizeRank(size CollectionSize) int {
	switch size {
	case CollectionSizeBounded:
		return 0
	case CollectionSizeUnknown:
		return 1
	}
	return 2
}

func Large(reason string, source CollectionSource) Traced {
	return Traced{CollectionProvenance: CollectionProvenance{Size: CollectionSizeLarge, Reason: reason, Source: source}}
}

// selfReferences is the TS parameter defaulting to 0.
func Bounded(reason string, count float64, selfReferences float64) Traced {
	if count > SMALL_COLLECTION_LIMIT {
		return Traced{CollectionProvenance: CollectionProvenance{
			Size:   CollectionSizeUnknown,
			Reason: reason + " may exceed " + jskit.NumberToString(SMALL_COLLECTION_LIMIT) + " entries",
		}}
	}
	boundedCount := count
	traced := Traced{CollectionProvenance: CollectionProvenance{Size: CollectionSizeBounded, Reason: reason}, Count: &boundedCount}
	if selfReferences != 0 && !math.IsNaN(selfReferences) {
		traced.SelfReferences = selfReferences
	}
	return traced
}

// The widest part when any part is not bounded: one large part makes the whole large.
func widest(parts []Traced) Traced {
	wide := parts[0]
	for _, part := range parts[1:] {
		if sizeRank(part.Size) > sizeRank(wide.Size) {
			wide = part
		}
	}
	return wide
}

// Bounded parts merged by `merge`, which receives every part's entry and self-reference counts.
func mergeBounded(parts []Traced, merge func(values []float64) float64) Traced {
	if len(parts) == 0 {
		return UNKNOWN
	}
	wide := widest(parts)
	if wide.Size != CollectionSizeBounded {
		return wide
	}
	counts := make([]float64, len(parts))
	selfReferences := make([]float64, len(parts))
	for index, part := range parts {
		counts[index] = SMALL_COLLECTION_LIMIT
		if part.Count != nil {
			counts[index] = *part.Count
		}
		selfReferences[index] = part.SelfReferences
	}
	return Bounded(wide.Reason, merge(counts), merge(selfReferences))
}

// Alternatives, only one of which is taken: as large as the largest.
func Combine(parts []Traced) Traced {
	return mergeBounded(parts, func(values []float64) float64 {
		largest := math.Inf(-1)
		for _, value := range values {
			largest = jsMax(largest, value)
		}
		return largest
	})
}

// jsMax is Math.max(left, right): NaN wins.
func jsMax(left float64, right float64) float64 {
	if math.IsNaN(left) || math.IsNaN(right) {
		return math.NaN()
	}
	return math.Max(left, right)
}

// Concatenations and additions: every part's entries end up in the whole.
func Sum(parts []Traced) Traced {
	return mergeBounded(parts, func(values []float64) float64 {
		total := 0.0
		for _, value := range values {
			total += value
		}
		return total
	})
}

// Nested repeats: each outer iteration runs every inner one.
func Product(parts []Traced) Traced {
	return mergeBounded(parts, func(values []float64) float64 {
		total := 1.0
		for _, value := range values {
			total *= value
		}
		return total
	})
}

// The size a small numeric literal states, ignoring its sign; ok is false for anything else.
func SmallLiteralValue(node *ast.Node) (size float64, ok bool) {
	if node == nil {
		return 0, false
	}
	value := ast.SkipOuterExpressions(node, ast.OEKAll)
	literal := value
	if ast.IsPrefixUnaryExpression(value) && value.AsPrefixUnaryExpression().Operator == ast.KindMinusToken {
		literal = value.AsPrefixUnaryExpression().Operand
	}
	if !ast.IsNumericLiteral(literal) {
		return 0, false
	}
	size, numeric := jskit.ToNumber(literal.Text())
	if numeric && size <= SMALL_COLLECTION_LIMIT {
		return size, true
	}
	return 0, false
}

func SmallLiteral(node *ast.Node) bool {
	_, ok := SmallLiteralValue(node)
	return ok
}

func StripExpression(expression *ast.Node) *ast.Node {
	current := expression
	for {
		skipped := ast.SkipOuterExpressions(current, ast.OEKAll)
		if !ast.IsAwaitExpression(skipped) {
			return skipped
		}
		current = skipped.Expression()
	}
}

func SymbolOf(node *ast.Node, trace *Trace) *ast.Symbol {
	typeChecker := trace.Context.Checker
	var symbol *ast.Symbol
	if ast.IsShorthandPropertyAssignment(node.Parent) && node.Parent.Name() == node {
		symbol = typeChecker.GetShorthandAssignmentValueSymbol(node.Parent)
	} else {
		symbol = typeChecker.GetSymbolAtLocation(node)
	}
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		return typeChecker.GetAliasedSymbol(symbol)
	}
	return symbol
}

func PropertyNameText(node *ast.Node) (text string, ok bool) {
	if node == nil {
		return "", false
	}
	if ast.IsIdentifier(node) || ast.IsStringLiteralLike(node) || ast.IsNumericLiteral(node) {
		return node.Text(), true
	}
	return "", false
}
