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

func TestMappedArrayConcat(t *testing.T) {
	const source = `
		type Row = { fields: number[] };
		export function collect(rows: Row[], other: Row) {
			let result: number[] = [];
			Object.values(rows).forEach((row) => { result = result.concat(row.fields.map(field => field + 1));
			});
			return result;
		}`
	checkConcatCases(t, source, []concatCase{
		{"direct.ts", "", "", true},
		{"plain.ts", "Object.values(rows)", "rows", true},
		{"destructured.ts", "(row) => { result = result.concat(row.fields", "({fields}) => { result = result.concat(fields", true},
		{"renamed.ts", "(row) => { result = result.concat(row.fields", "({fields: values}) => { result = result.concat(values", true},
		{"block.ts", "field => field + 1", "field => { return field + 1; }", true},
		{"unrelated.ts", "row.fields", "other.fields", false},
		{"local.ts", "result = result.concat(row.fields", "const fields = [1]; result = result.concat(fields", false},
		{"conditional.ts", "result = result.concat", "if (!result.length) result = result.concat", false},
		{"once.ts", "result = result.concat", "if (result.length) return; result = result.concat", false},
		{"alias.ts", "Object.values(rows)", "const alias = result; Object.values(rows)", false},
		{"hoisted.ts", "});", "clear(); }); function clear() { result.length = 0; }", false},
		{"unrelated-helper.ts", "});", "clear(); }); function clear() { other.fields.length = 0; }", true},
		{"reset.ts", "result = result.concat", "result = []; result = result.concat", false},
		{"mutated.ts", "result = result.concat", "result.pop(); result = result.concat", false},
		{"seed.ts", "number[] = []", "number[] = [1]", false},
		{"tuple.ts", "fields: number[]", "fields: [number]", false},
		{"custom.ts", "fields: number[]", "fields: { map(fn: (x: number) => number): number[] }", false},
		{"fixed.ts", "Object.values(rows)", "const few = [other]; Object.values(few)", false},
		{"bounded.ts", "Object.values(rows)", "Object.values(rows.slice(0, 2))", false},
	})
}

type concatCase struct {
	file, before, after string
	confirmed           bool
}

func checkConcatCases(t *testing.T, source string, samples []concatCase) {
	t.Helper()
	files := make(map[string]string)
	for _, sample := range samples {
		files[sample.file] = strings.Replace(source, sample.before, sample.after, 1)
		if sample.before != "" && files[sample.file] == source {
			t.Fatalf("%s fixture unchanged", sample.file)
		}
	}
	project := testprogram.New(t, files)
	const ruleID = "loop-copy-accumulator"
	for _, sample := range samples {
		file := project.File(t, sample.file)
		for _, proofOnly := range []bool{false, true} {
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
			context.Scan.ProofOnlyRules = map[string]bool{ruleID: proofOnly}
			reports, confirmed := 0, 0
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				reports++
				if report.Details != nil && report.Details.String("confidenceReason") == evidence.MappedArrayConcat && report.ContextualReason == "" {
					confirmed++
				}
			}
			tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
				if ast.IsBinaryExpression(node) {
					CheckCollectionAssignment(node, context)
				}
			})
			if (confirmed == 1) != sample.confirmed || proofOnly && reports != confirmed || !proofOnly && sample.file == "unrelated.ts" && reports != 1 {
				t.Errorf("%s proofOnly=%v: got %d reports, %d confirmed, want confirmed=%v", sample.file, proofOnly, reports, confirmed, sample.confirmed)
			}
		}
	}
}

func TestGroupedArrayConcat(t *testing.T) {
	const source = `
		import { groupBy } from "lodash-es";
		type Row = { key: string, value: number };
		export function collect(rows: Row[]) {
			let result: number[] = rows.filter(row => !row.key).map(row => row.value);
			if (result.length < rows.length) {
				const groups = groupBy(rows.filter(row => row.key), (row: Row) => row.key);
				for (const [key, fields] of Object.entries(groups)) {
					result = result.concat(fields.map((field: Row, index: number) => field.value + index));
				}
			}
			return result;
		}`
	checkConcatCases(t, source, []concatCase{
		{"grouped.ts", "", "", true},
		{"numeric.ts", "key: string", "key: number", true},
		{"object-key.ts", "key: string", "key: {id: string}", false},
		{"opaque-key.ts", "key: string", "key: any", false},
		{"mixed-key.ts", "key: string", "key: number | {id: string}", false},
		{"nullable-only.ts", "key: string", "key: null | undefined", false},
		{"unfiltered.ts", "rows.filter(row => row.key)", "rows", true},
		{"projected.ts", "collect(rows: Row[]) {", "collect(payload: { items?: { row: Row }[] }) { const rows = payload.items!.filter(item => item.row).map(item => item.row) as Row[];", true},
		{"lodash.ts", "lodash-es", "lodash", true},
		{"empty.ts", "rows.filter(row => !row.key).map(row => row.value)", "[]", true},
		{"other.ts", "lodash-es", "helpers", false},
		{"shadow.ts", "const groups", "const groupBy = (...args: unknown[]) => ({ a: rows }); const groups", false},
		{"bounded.ts", "rows.filter(row => row.key)", "[rows[0]]", false},
		{"literal.ts", "collect(rows: Row[]) {", "collect() { const rows: Row[] = [{ key: 'only', value: 1 }];", false},
		{"single.ts", "rows.filter(row => row.key)", "rows.filter(row => row.key === 'only')", false},
		{"filtered-alias.ts", "collect(rows: Row[]) {", "collect(input: Row[]) { const rows = input.filter(row => row.key === 'only');", false},
		{"reassigned.ts", "let result", "rows = rows.filter(row => row.key === 'only'); let result", false},
		{"destructured.ts", "let result", "({ rows } = { rows: rows.slice(0, 1) }); let result", false},
		{"array-target.ts", "let result", "[rows] = [rows.slice(0, 1)]; let result", false},
		{"alias-write.ts", "let result", "const alias = rows; alias.length = 1; let result", false},
		{"unknown-use.ts", "let result", "prepare(rows); let result", false},
		{"late-use.ts", "return result;", "consume(rows); return result;", true},
		{"shadowed-source.ts", "let result", "{ let rows: Row[] = []; rows = rows.slice(0, 1); } let result", true},
		{"other-filter.ts", "rows.filter(row => row.key)", "rows.filter(row => row.value)", false},
		{"async.ts", "(row: Row) => row.key", "async (row: Row) => row.key", false},
		{"async-filter.ts", "rows.filter(row => row.key)", "rows.filter(async row => row.key)", false},
		{"fixed-key.ts", "key: string", "key: 'a' | 'b'", false},
		{"constant.ts", "(row: Row) => row.key", "() => 'all'", false},
		{"alias.ts", "for (const", "const alias = groups; for (const", false},
		{"mutate.ts", "for (const", "groups.x = []; for (const", false},
		{"reset.ts", "result = result.concat", "result = []; result = result.concat", false},
		{"escaped.ts", "const groups", "const previous = result; const groups", false},
		{"foreign.ts", "fields.map", "rows.map", false},
		{"once.ts", "result = result.concat", "if (key) break; result = result.concat", false},
		{"rest.ts", "[key, fields]", "[key, ...fields]", false},
	})
}

func TestGroupedArrayConcatUsesSourceField(t *testing.T) {
	const source = `
		import { groupBy } from "lodash-es";
		type FieldMeta = { group: string | null };
		export function collect(payload: {fields?: {meta: FieldMeta | null}[]}) {
			const rows = payload.fields!.filter(field => field.meta).map(field => field.meta) as FieldMeta[];
			let sorted = rows.filter(field => !field.group).map(field => field);
			if (sorted.length < rows.length) {
				const groups = groupBy(rows.filter(field => field?.group), field => field?.group);
				for (const [name, fields] of Object.entries(groups)) {
					sorted = sorted.concat(fields.map((field, index) => ({ ...field, sort: index + 1 })));
				}
			}
			return sorted;
		}`
	checkConcatCases(t, source, []concatCase{
		{"nullable-group.ts", "", "", true},
		{"projected-write.ts", "let sorted", "rows.length = 1; let sorted", false},
		{"partial-meta.ts", "meta: FieldMeta | null", "meta?: Partial<FieldMeta> | null", true},
		{"widened-group.ts", "meta: FieldMeta | null", "meta: {group: 'only'} | null", false},
		{"object-group.ts", "string | null", "{id: string} | null", false},
		{"fixed-group.ts", "string | null", "'red' | 'blue' | null", false},
		{"unknown-group.ts", "string | null", "unknown", false},
	})
}
