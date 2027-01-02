package ormprisma

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collectionanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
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
		{"query({ 'take': 10, limit: 7 })", "take: small literal", 10},
		{"query({ ['other']: 10, limit: 7 })", "", 0},
		{"query({ take: 3, ['take']: 101 })", "take: page size", 0},
		{"query({ 'take': 101, ...{ ['take']: 4 } })", "take: small literal", 4},
		{"query({ 'take': 3, [key]: 5 })", "options may set a limit", 0},
		{"query({ [key]: 3, ['take']: 5 })", "take: small literal", 5},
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

func TestCollectionComputedLimitOptions(t *testing.T) {
	const source = `function options(other: {take?: number}) {
		const key = 'take' as const;
		const page = { [key]: 7 };
		return [{ ...other, ...page }, { ...page, ...other }];
	}`
	project := testprogram.New(t, map[string]string{"options.ts": source})
	items := testprogram.Find(project.File(t, "options.ts"), ast.IsReturnStatement).Expression().Elements()
	for index, expected := range []string{"take: small literal", "options may set a limit"} {
		limit := effectiveLimit(items[index], []string{"take"}, project.Checker, 0)
		if limit == nil || limit.Reason != expected {
			t.Errorf("case %d: got %+v, want %q", index, limit, expected)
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
		steps := slices.Collect(chainCalls(collectionStatement(test.source).Expression()))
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
	windows := []struct {
		source string
		want   float64
	}{
		{"[1, 2, 3].slice(-2)", 2},
		{"[1, 2, 3].slice(-0)", 3},
		{"[1, 2, 3].slice(-0.5)", 3},
		{"[1, 2, 3].slice(0, -1)", 3},
		{"[1, 2, 3].slice(1, 2)", 1},
		{"[1, 2, 3].slice(-1, 2)", 1},
		{"[1, 2, 3].slice(200, 201)", 1},
		{"[1, 2, 3].slice(-202, -200)", 2},
		{"[1, 2, 3].slice(1, 0)", 0},
		{"[1, 2, 3].slice(0, 0)", 0},
	}
	expressions := make([]string, len(windows))
	for index, test := range windows {
		expressions[index] = test.source
	}
	project := testprogram.New(t, map[string]string{"windows.ts": strings.Join(expressions, ";\n")})
	file := project.File(t, "windows.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	for index, test := range windows {
		call := tsx.Statements(file.AsNode())[index].Expression()
		result := classifySlice(call, call.Expression().Expression(), newTrace(context))
		if result.Count == nil || *result.Count != test.want {
			t.Errorf("%s: %+v, want %v", test.source, result, test.want)
		}
	}
	for _, test := range []struct {
		source string
		want   float64
	}{
		{"Array.from({ length: 2, length: 9 })", 9},
		{"Array.from({ length: 2, length: 200 })", -1},
		{"Array.from({ length: 2, ...more })", -1},
		{"Array.from({ length: 2, [Symbol.iterator]: iterate })", -1},
		{"Array.from({ length: 2, __proto__: iterable })", -1},
		{"Array.from({ 0: 'a', length: 2 })", 2},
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

func TestCollectionWindowProvenance(t *testing.T) {
	const source = `
	declare const users: readonly number[];
	declare const custom: { slice(start: number, end: number): number[] };
	const page = 1000;
	const large = { length: 200 };
	const changed = { length: 1 };
	changed.length = 500;
	const small = { length: 2 };
	const alias = large;
	const wrapper = { slice: () => users };
	declare const flag: boolean;
	function read() {
		return [
			users.slice(-0), users.slice(0, -1), users.slice(page, 1003),
			users.slice(-510, -500), custom.slice(0, 1),
			Array.from(large), Array.from(changed), Array.from(small),
			Array.from(alias), Array.from(flag ? large : small), wrapper.slice(),
			Array.from(flag ? [1, 2] : [3]),
		];
	}`
	project := testprogram.New(t, map[string]string{"windows.ts": source})
	file := project.File(t, "windows.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	cases := testprogram.Find(file, ast.IsReturnStatement).Expression().Elements()
	for index, expected := range []float64{-1, -1, 3, 10, -1, -1, -1, 2, -1, -1, -1, 2} {
		result := classify(cases[index], newTrace(context))
		if expected < 0 && result.Size != "unknown" || expected >= 0 && (result.Count == nil || *result.Count != expected) {
			t.Errorf("case %d: %+v, want upper bound %v (-1 for unknown)", index, result, expected)
		}
	}
}

func TestArrayOfProvenance(t *testing.T) {
	const limit = collectionanalysis.SMALL_COLLECTION_LIMIT
	cases := []struct {
		name, source string
		want         int
	}{
		{"empty", "Array.of()", 0},
		{"single number", "Array.of(1000)", 1},
		{"objects", "Array.of({a: 1}, {a: 2})", 2},
		{"at limit", "Array.of(" + strings.Repeat("1,", limit) + ")", limit},
		{"over limit", "Array.of(" + strings.Repeat("1,", limit+1) + ")", -1},
		{"spread", "declare const rows: number[]; Array.of(1, ...rows)", -1},
		{"tuple spread", "declare const pair: [number, number]; Array.of(...pair)", -1},
		{"shadow", "function read(Array: ArrayConstructor) { return Array.of(1) }", -1},
		{"replaced", "declare const custom: typeof Array.of; Array.of = custom; Array.of(1)", -1},
		{"alias", "declare const custom: typeof Array.of; const alias = Array; alias.of = custom; Array.of(1)", -1},
	}
	files := make(map[string]string, len(cases))
	for _, sample := range cases {
		files[sample.name+".ts"] = "export {}; " + sample.source
	}
	project := testprogram.New(t, files)
	for _, sample := range cases {
		t.Run(sample.name, func(t *testing.T) {
			file := project.File(t, sample.name+".ts")
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
			call := testprogram.Find(file, ast.IsCallExpression)
			result := classify(call, newTrace(context))
			if sample.want < 0 {
				if result.Size != collectionanalysis.CollectionSizeUnknown {
					t.Errorf("unexpected provenance: %+v", result)
				}
			} else if result.Size != collectionanalysis.CollectionSizeBounded || result.Count == nil || *result.Count != float64(sample.want) {
				t.Errorf("got %+v, want bound %d", result, sample.want)
			}
		})
	}
}

func TestCollectionReplacedArrayFrom(t *testing.T) {
	const source = `
	declare const custom: typeof Array.from;
	Array.from = custom;
	const result = Array.from({length: 2});`
	project := testprogram.New(t, map[string]string{"replaced.ts": source})
	file := project.File(t, "replaced.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	call := testprogram.Find(file, ast.IsCallExpression)
	if result := CollectionProvenance(call, context); result.Size != "unknown" {
		t.Fatalf("assumed standard Array.from after reassignment: %+v", result)
	}
}

func TestCollectionPromiseBinding(t *testing.T) {
	const source = `
	declare const other: number[][];
	async function read() {
		const [,second,missing] = await Promise.all([[1], [2, 3]]);
		const [,shifted] = await Promise.all([...other, [2, 3]]);
		const [...rest] = await Promise.all([[2, 3]]);
		return [second, missing, shifted, rest];
	}
	`
	project := testprogram.New(t, map[string]string{"collection.ts": source})
	file := project.File(t, "collection.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	items := testprogram.Find(file, ast.IsReturnStatement).Expression().Elements()
	if result := classify(items[0], newTrace(context)); result.Size != "bounded" || traceCount(result) != 2 {
		t.Errorf("Promise.all lost the second source, got %+v", result)
	}
	for _, item := range items[1:] {
		if result := CollectionProvenance(item, context); result.Size != "unknown" {
			t.Errorf("unexpected source for %s: %+v", item.Text(), result)
		}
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
