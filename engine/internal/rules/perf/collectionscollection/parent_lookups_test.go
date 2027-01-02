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

func TestSameArrayParentLookup(t *testing.T) {
	const source = `
	declare function fail(): never;
	type Entry = { key: string, parentKey: string | null, nested?: Entry[] };
	export function assemble(rows: Entry[], other: Entry[]) {
		const roots: Entry[] = [];
		rows.forEach(item => {
			const parent = item.parentKey ? rows.find(row => row.key === item.parentKey) : null;
			const present = parent?.nested?.find(entry => entry.key === item.key);
			if (present) return;
			if (parent) {
				parent.nested = parent.nested || [];
				parent.nested.push(item);
			} else roots.push(item);
		});
		return roots;
	}`
	cases := []struct {
		file, before, after string
		want                int
	}{
		{"tree.ts", "", "", 1},
		{"reversed.ts", "row.key === item.parentKey", "item.parentKey === row.key", 1},
		{"other.ts", "rows.find", "other.find", 0},
		{"tuple.ts", "rows: Entry[]", "rows: [Entry, Entry]", 0},
		{"guard.ts", "rows.forEach", "if (rows.length > 8) return []; rows.forEach", 0},
		{"cap.ts", "rows.forEach", "const checked = rows.length <= 8 || fail(); rows.forEach", 0},
		{"different.ts", "item.parentKey ?", "item.key ?", 0},
		{"changed.ts", "parent.nested.push(item)", "parent.key = item.key; parent.nested.push(item)", 0},
		{"indexed.ts", "parent.nested.push(item)", "item['parentKey'] = null; parent.nested.push(item)", 0},
		{"unrelated.ts", "parent.nested.push(item)", "roots.push(item)", 0},
		{"callback.ts", "parent.nested.push(item)", "const attach = () => parent.nested.push(item)", 0},
		{"bounded.ts", "export function", `assemble([{ key: "only", parentKey: null }], []); function`, 0},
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
				t.Errorf("%s proofOnly=%v: got %d confirmations, want %d", sample.file, proofOnly, confirmed, sample.want)
			}
		}
	}
}
