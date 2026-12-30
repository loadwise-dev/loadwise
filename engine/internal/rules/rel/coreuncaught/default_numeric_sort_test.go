package coreuncaught

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

func TestDefaultNumericSortReportsTheMethodOnlyOnNumberArrays(t *testing.T) {
	const source = `
	declare const numbers: number[];
	declare const optional: number[] | undefined;
	declare const custom: { sort(): number[] };
	declare const unknownItems: unknown[];
	declare const mixed: (number | string)[];
	declare const bigNumbers: bigint[];
	numbers.slice().sort();
	numbers.map(value => value * 2).toSorted();
	optional?.sort();
	numbers['sort']();
	numbers.toSorted(undefined);
	numbers.sort(void 0);
	numbers['sort']((left, right) => left - right);
	numbers.sort(null);
	function ordered(undefined: (left: number, right: number) => number) { numbers.sort(undefined); }
	declare const key: 'sort' | 'reverse';
	numbers[key]();
	bigNumbers.sort();
	mixed.sort();
	unknownItems.toSorted();
	custom.sort();
	numbers.sort((left, right) => left - right);
	numbers.reverse();
	`
	project := testprogram.New(t, map[string]string{"sort.ts": source}, func(options *core.CompilerOptions) {
		options.Lib = []string{"lib.es2023.d.ts"}
	})
	file := project.File(t, "sort.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	CheckDefaultNumericSorts(context)
	want := []int{
		strings.Index(source, "sort();"),
		strings.Index(source, "toSorted();"),
		strings.Index(source, "optional?.sort();") + len("optional?."),
		strings.Index(source, "'sort'"),
		strings.Index(source, "toSorted(undefined)"),
		strings.Index(source, "sort(void 0)"),
	}
	findings := context.Findings()
	if len(findings) != len(want) {
		t.Fatalf("reported %d default sorts, want %d", len(findings), len(want))
	}
	for index, position := range want {
		line, column := context.LineAndColumn(position)
		finding := findings[index]
		if finding.RuleID() != "numeric-array-default-sort" || finding.Line() != line || finding.Column() != column {
			t.Errorf("got %s at %d:%d, want default sort at %d:%d", finding.RuleID(), finding.Line(), finding.Column(), line, column)
		}
	}
}
