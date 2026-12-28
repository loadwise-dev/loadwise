package queryloopsquery

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestArrayFromBatchSource(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"main.ts": "function load(groups: number[][]) { return Promise.all(Array.from(groups, ids => query(ids))); }",
	})
	file := project.File(t, "main.ts")
	call := findCall(t, file, "query(")
	owner := collections.FindRepeatOwner(call, project.Checker)
	if owner == nil || testprogram.Text(file, collections.IterationInput(owner)) != "groups" ||
		!IsBatchCollection(call.Arguments()[0], owner, project.Checker, 0) {
		t.Fatal("the mapper receives an entire batch from groups")
	}
}

func TestArrayFromQueryConsumption(t *testing.T) {
	const header = `declare function query(id: number): Promise<number>;
		async function load(ids: number[], unique: Set<number>, other: any) {`
	for _, sample := range []struct {
		body string
		want bool
	}{
		{"await Promise.all(Array.from(unique, async id => query(id)))", true},
		{"await Promise.all(Array.from(ids, id => query(id)))", true},
		{"Array.from(ids, async id => await query(id))", true},
		{"Array.from(ids, id => query(id))", false},
		{"Array.from(ids, id => () => query(id))", false},
		{"Array.from([], async id => query(id))", false},
		{"Array.from([1], async id => query(id))", false},
		{"Array.from([1,2], async id => query(id))", false},
		{"Array.from(new Set([1,2]), async id => query(id))", false},
		{"Array.from(new Set<number>(), async id => query(id))", false},
		{"Array.from(new Set(ids), async id => query(id))", true},
		{"Array.from({length: 1}, async (_, i) => query(i))", false},
		{"other.from(ids, async id => query(id))", false},
		{"Array.from(other, async id => query(id))", false},
		{"const Array = {from: (ids: number[], fn: Function) => fn}; Array.from(ids, async id => query(id))", false},
		{"const Promise = {all: (items: unknown[]) => items}; Promise.all(Array.from(ids, id => query(id)))", false},
		{"for (const id of ids) other.on('run', async () => query(id))", false},
	} {
		t.Run(sample.body, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{"main.ts": header + sample.body + "}"})
			call := findCall(t, project.File(t, "main.ts"), "query(")
			owner := collections.FindRepeatOwner(call, project.Checker)
			report := owner != nil && ConsumesLazyQuery(call, project.Checker) &&
				ShouldReportLoopQuery(call, project.Checker, model.LoopQueryOptions{Owner: owner})
			if report != sample.want {
				t.Fatalf("report repeated query = %t, want %t", report, sample.want)
			}
		})
	}
}
