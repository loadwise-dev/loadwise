package ormprisma

import (
	"reflect"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collectionanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestLiteralArrayReturnBound(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"rows.ts": `export function rows(ready: boolean) {
			if (!ready) return [];
			return [1, 2, 3];
		}`,
		"other.ts": `export const rows = () => [4];
			export function spread() { return [1, ...[2, 3]]; }
			export function mixed(input: number[]) { if (!input) return []; return input; }
			export function large() { return [` + strings.Repeat("1,", collectionanalysis.SMALL_COLLECTION_LIMIT+1) + `]; }`,
		"use.ts": `import {rows} from "./rows";
			import {rows as other, spread, mixed, large} from "./other";
			rows(true); rows(false); other(); spread(); mixed([1, 2]); large();`,
	})
	file := project.File(t, "use.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
	calls := tsx.Statements(file.AsNode())[2:]
	first, second, other := calls[0].Expression(), calls[1].Expression(), calls[2].Expression()
	cold := helperReturns(first, newTrace(context))
	want := collectionanalysis.Bounded("helper returns array literal", 3, 0)
	if !reflect.DeepEqual(cold, &want) {
		t.Fatalf("cold: %+v", cold)
	}
	*cold.Count = 99 // A caller must not mutate a later result.
	trace := newTrace(context)
	trace.Steps = maxTraceSteps - 2
	if warm := helperReturns(second, trace); !reflect.DeepEqual(warm, &want) || trace.Steps != maxTraceSteps ||
		trace.HelperHops != 0 || len(trace.Visiting) != 0 {
		t.Fatalf("exact budget: %+v, trace %+v", warm, trace)
	}
	trace.Steps = maxTraceSteps - 1
	if limited := helperReturns(first, trace); limited == nil || limited.Size != collectionanalysis.CollectionSizeUnknown ||
		trace.Steps != maxTraceSteps+1 {
		t.Fatalf("short budget: %+v, steps %d", limited, trace.Steps)
	}

	bound := recentArrayReturn.InProgram(context.Program, func() *arrayReturnBound { return new(arrayReturnBound) })
	if bound.helper == nil || bound.steps != 2 || bound.length != 3 {
		t.Fatalf("expected two literal returns, got %+v", bound)
	}
	trace = newTrace(context)
	trace.HelperHops = maxHelperHops
	if helperReturns(second, trace) != nil {
		t.Fatal("warm bound bypassed helper depth")
	}
	trace.HelperHops = 0
	trace.Visiting[bound.helper] = true
	if helperReturns(first, trace) != nil || trace.Steps != 0 {
		t.Fatal("warm bound bypassed recursion guard")
	}

	wantOther := collectionanalysis.Bounded("helper returns array literal", 1, 0)
	if got := helperReturns(other, newTrace(context)); !reflect.DeepEqual(got, &wantOther) {
		t.Fatalf("same name in other module: %+v", got)
	}
	saved := *bound
	for _, statement := range calls[3:] {
		if got := helperReturns(statement.Expression(), newTrace(context)); got == nil || *bound != saved {
			t.Fatalf("spread, parameter or oversized return changed memo: %+v, result %+v", bound, got)
		}
	}
	if got := helperReturns(first, newTrace(context)); !reflect.DeepEqual(got, &want) {
		t.Fatalf("after eviction: %+v", got)
	}
}
