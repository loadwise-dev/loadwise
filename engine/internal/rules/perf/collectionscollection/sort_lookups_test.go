package collectionscollection

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestPairedSortLookups(t *testing.T) {
	const source = `
	type Row = { item: { id: string, code: string, time: number } };
	type Pair = readonly [Row, Row];
	export function order(rows: Row[], other: Row[]) {
		const entries = rows.map(row => ({ info: { id: row.item.id, code: row.item.code } }));
		return entries.sort((left, right) => {
			const first = rows.find(row => row.item.id === left.info?.id)?.item.time;
			const second = rows.find(entry => right.info?.id === entry.item.id)?.item.time;
			return (first ?? 0) - (second ?? 0);
		});
	}`
	cases := []struct {
		file, before, after string
		want                int
	}{
		{"pair.ts", "", "", 2},
		{"readonly.ts", "rows: Row[]", "rows: readonly Row[]", 2},
		{"tuple.ts", "rows: Row[]", "rows: Pair", 0},
		{"chained.ts", "const entries = rows.map(row => ({ info: { id: row.item.id, code: row.item.code } }));\n\t\treturn entries", "return rows.map(row => ({info: row.item}))", 2},
		{"other.ts", "rows.map", "other.map", 0},
		{"mixed.ts", "second = rows", "second = other", 0},
		{"repeated.ts", "right.info", "left.info", 0},
		{"probe.ts", "right.info?.id", "right.info?.code", 0},
		{"key.ts", "entry.item.id", "entry.item.code", 0},
		{"single.ts", "rows.find(entry => right.info?.id === entry.item.id)?.item.time", "0", 0},
		{"mutation.ts", "return entries", "rows.length = 1; return entries", 0},
		{"resize.ts", "return entries", "entries.pop(); return entries", 0},
		{"escape.ts", "return entries", "const alias = rows; alias.pop(); return entries", 0},
		{"local.ts", "function order(rows: Row[], other: Row[]) {", "async function order(read: () => Promise<Row[]>) { const rows = await read();", 2},
		{"alias.ts", "rows: Row[], other: Row[]) {", "other: Row[]) { const rows = other;", 0},
		{"guard.ts", "const first", "if (!right.info) return 0; const first", 0},
		{"short.ts", "rows: Row[]", "rows: Row[] = [{item:{id:'a',code:'b',time:1}}]", 0},
		{"custom.ts", "rows: Row[]", "rows: {map(fn:(row:Row)=>unknown):any[]; find(fn:(row:Row)=>boolean):Row}", 0},
	}
	files := make(map[string]string)
	for _, sample := range cases {
		files[sample.file] = strings.Replace(source, sample.before, sample.after, 1)
		if sample.before != "" && files[sample.file] == source {
			t.Fatalf("%s: fixture did not change", sample.file)
		}
	}
	project := testprogram.New(t, files)
	for _, sample := range cases {
		file := project.File(t, sample.file)
		for _, proofOnly := range []bool{false, true} {
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
			context.Scan.ProofOnlyRules = map[string]bool{findRuleID: proofOnly}
			confirmed := 0
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				if report.RuleID == findRuleID && report.ContextualReason == "" && report.Details != nil &&
					report.Details.String("confidenceReason") == evidence.RepeatedSearch {
					confirmed++
				}
			}
			tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
				if ast.IsCallExpression(node) {
					checkCollectionCall(context, node)
				}
			})
			if confirmed != sample.want {
				t.Errorf("%s proofOnly=%v: confirmed %d, want %d", sample.file, proofOnly, confirmed, sample.want)
			}
		}
	}
}
