package ormprisma

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/collectionanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func collectionStatement(source string) *ast.Node {
	const name = "/collection.ts"
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: name}, source, core.ScriptKindTS)
	return tsx.Statements(file.AsNode())[0]
}

func TestCollectionLimitOrder(t *testing.T) {
	for _, test := range []struct {
		source string
		reason string
		count  float64
	}{
		{"query({ take: 3, ...{ take: 5 }, ...{ other: 9 } })", "take: small literal", 5},
		{"query({ ...{ take: 101 }, take: -2 })", "take: small literal", 2},
		{"query({ take: 3, ...{ take: 101 } })", "take: page size", 0},
		{"query({ take: 2, get take() { return 0 } })", "options may set a limit", 0},
		{"query({ 'take': 10, limit: 7 })", "", 0},
		{"query({ take: 0 })", "take: small literal", 0},
		{"db.take(2).limit(3).query()", ".limit() small literal", 3},
		{"db.take(pageSize).query()", ".take() page size", 0},
		{"db.take(8).query({take:5})", "take: small literal", 5},
	} {
		call := collectionStatement(test.source).Expression()
		limit := limitOf(call, &ormListCallInfo{limitOptions: optionsIn("take")}, nil)
		if test.reason == "" {
			if limit != nil {
				t.Errorf("%s: unexpected limit %+v", test.source, limit)
			}
			continue
		}
		if limit == nil || limit.Reason != test.reason || (limit.Count != nil && *limit.Count != test.count) || (test.count != 0 && limit.Count == nil) {
			t.Errorf("%s: got %+v, want %q (%v)", test.source, limit, test.reason, test.count)
		}
	}
}

func TestCollectionChainLimits(t *testing.T) {
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"db.select().from(rows).limit(8)", true},
		{"db.select().then(use).limit(8)", false},
		{"db.select().catch(use).take(8)", false},
		{"db.select().finally(done).limit(8)", false},
	} {
		steps := chainCalls(collectionStatement(test.source).Expression())
		limit := chainLimit(steps[len(steps)-1])
		if (limit != nil) != test.want || (limit != nil && traceCount(*limit) != 8) {
			t.Errorf("%s: %+v", test.source, limit)
		}
	}
}

func TestCollectionLiteralCounts(t *testing.T) {
	for _, test := range []struct {
		source string
		size   collectionanalysis.CollectionSize
		count  float64
	}{
		{"'a😀'", "bounded", 3},
		{"'" + strings.Repeat("😀", 51) + "'", "unknown", 0},
		{"[1, ...[2, 3], 4]", "bounded", 4},
		{"({a: 1, ...{b: 2, c: 3}})", "bounded", 3},
		{"[[1], [2, 3]][1]", "bounded", 2},
		{"[[1], [2, 3]][0.5]", "unknown", 0},
		{"[...[1], [2, 3]][1]", "unknown", 0},
		{"[[1], ...[2, 3]][0]", "bounded", 1},
		{"false ? [1] : [1,2,3]", "bounded", 3},
		{"[1] ?? [2,3]", "bounded", 2},
		{"[1,2] && []", "bounded", 0},
	} {
		result := classify(collectionStatement(test.source).Expression(), newTrace(nil))
		if result.Size != test.size || (test.size == "bounded" && traceCount(result) != test.count) {
			t.Errorf("%s: %+v", test.source, result)
		}
	}
}

func TestCollectionSliceAndStaticBounds(t *testing.T) {
	for _, test := range []struct {
		source string
		want   float64
	}{
		{"[1, 2, 3].slice(-2)", 2},
		{"[1, 2, 3].slice(0, -1)", 3},
		{"[1, 2, 3].slice(1, 2)", 2},
		{"[1, 2, 3].slice(-1, 2)", 3},
		{"[1, 2, 3].slice(0, 0)", 0},
	} {
		call := collectionStatement(test.source).Expression()
		result := classifySlice(call, call.Expression().Expression(), newTrace(nil))
		if result.Count == nil || *result.Count != test.want {
			t.Errorf("%s: %+v, want %v", test.source, result, test.want)
		}
	}
	for _, test := range []struct {
		source string
		want   float64
	}{
		{"Array.from({ length: 2, length: 9 })", 2},
		{"Array.from({ length: -1 })", -1},
		{"Array.from({ length: 101 })", -1},
		{"Array.from([1, ...[2, 3]])", 3},
	} {
		result := classifyStaticCall(collectionStatement(test.source).Expression(), "Array.from", newTrace(nil))
		if test.want < 0 && result.Size != "unknown" || test.want >= 0 && traceCount(result) != test.want {
			t.Errorf("%s: %+v", test.source, result)
		}
	}
}

func TestCollectionPromiseBinding(t *testing.T) {
	call := collectionStatement("await Promise.all([[1], [2, 3]])").Expression()
	second := promiseAllElement(call, 1)
	if second == nil || len(second.Elements()) != 2 || promiseAllElement(call, 2) != nil {
		t.Fatal("Promise.all must keep the literal element order")
	}
}

func TestCollectionGrowth(t *testing.T) {
	initial := collectionanalysis.Bounded("initial", 1, 0)
	added := collectionanalysis.Bounded("self copy", 1, 2)
	zero := repeatedAddition(collectionanalysis.Bounded("zero", 0, 0), added)
	twice := repeatedAddition(collectionanalysis.Bounded("twice", 2, 0), added)
	if zero.GrowthFactor == nil || *zero.GrowthFactor != 1 || twice.GrowthFactor == nil || *twice.GrowthFactor != 4 {
		t.Fatal("wrong self-copy exponents")
	}
	if total := withAdditions(initial, []collectionanalysis.Traced{twice, twice}); total.Size != "bounded" || traceCount(total) != 80 {
		t.Errorf("two additions: %+v", total)
	}
	if total := withAdditions(initial, []collectionanalysis.Traced{twice, twice, twice}); total.Size != "unknown" {
		t.Errorf("overflow: %+v", total)
	}
	if result := repeatedAddition(collectionanalysis.Bounded("seven", 7, 0), added); result.Reason != "accumulator copies itself repeatedly" {
		t.Errorf("growth limit: %+v", result)
	}
}

func TestCollectionSourceProperties(t *testing.T) {
	response := unknownTrace("HTTP response")
	response.Response = true
	field := "metadata"
	intermediate := classifyProperty(response, &field)
	if finish(intermediate).Reason != "HTTP response without a list property" {
		t.Errorf("non-list response: %+v", intermediate)
	}
	list := "items"
	rows := classifyProperty(intermediate, &list)
	if rows.Source != "http-response" || rows.Reason != "list response .items" {
		t.Errorf("list response: %+v", rows)
	}
	empty := ""
	if classifyProperty(rows, &empty).Reason != "list response .items." || classifyProperty(rows, nil).Reason != "list response .items.[key]" {
		t.Error("empty and missing property names must differ")
	}
}

func TestCollectionVisibility(t *testing.T) {
	for _, test := range []struct {
		source string
		local  bool
	}{
		{"function collect() {}", true},
		{"function collect() {} export { collect as exported };", false},
		{"function collect() {} export { other as collect };", true},
		{"export default function collect() {}", false},
		{"function collect() {} module.exports=collect;", false},
		{"function collect() {} // exports", false},
		{"function collect() {} // myexports", true},
	} {
		if got := callableOnlyInProgram(collectionStatement(test.source)); got != test.local {
			t.Errorf("%s: local=%v", test.source, got)
		}
	}
}

func TestCollectionConfidenceDetails(t *testing.T) {
	for _, test := range []struct {
		source collectionanalysis.CollectionSource
		reason string
	}{
		{"database", "The loop walks rows from a database query (rows), so the repeated work grows with stored data."},
		{"request", "The loop walks request input (rows), so the caller controls how often the work repeats."},
	} {
		domain := LoopDomain{Kind: loopDomainSource, Provenance: collectionanalysis.CollectionProvenance{Size: "large", Source: test.source, Reason: "rows"}}
		details := ConfirmedSourceDetails(domain)
		if details == nil || !slices.Equal(details.Extra.Keys(), []string{"confidence", "confidenceReason"}) || details.Extra.String("confidence") != "confirmed" || details.Extra.String("confidenceReason") != test.reason {
			t.Errorf("%s: %+v", test.source, details)
		}
		if _, ok := BoundedDomainReason(domain); ok {
			t.Error("source has a bounded reason")
		}
	}
	bounded := LoopDomain{Kind: loopDomainBounded, Reason: "small"}
	if reason, ok := BoundedDomainReason(bounded); !ok || reason != "small" || ConfirmedSourceDetails(bounded) != nil {
		t.Error("wrong bounded details")
	}
}
