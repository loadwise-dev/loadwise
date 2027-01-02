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

func TestJSONEntryCopies(t *testing.T) {
	const source = `
		export class Transform {
			async run(rows: Record<string, unknown>) {
				for (const [name, row] of Object.entries(rows)) {
					this.convert(name, row);
				}
			}
			private convert(kind: string, input: any) {
				return Object.entries(input).reduce((acc, [key, value]: [string, any]) => {
					if (kind === 'json') return {...acc, [key]: value ? JSON.parse(value) : value};
					return {...acc, [key]: value};
				}, {});
			}
		}`
	// Fill the first caller batch with calls to a different method.
	const firstBatch = 20
	unrelated := "const other = { convert(value: unknown) {} }; " + strings.Repeat("other.convert(rows); ", firstBatch)
	cases := []struct {
		file, before, after string
		confirmed           bool
	}{
		{"decode.ts", "", "", true},
		{"late.ts", "this.convert(name, row);", unrelated + "this.convert(name, row);", true},
		{"bounded.ts", "this.convert(name, row);", unrelated + "this.convert(name, {a: 1});", false},
		{"encode.ts", "value ? JSON.parse(value) : value", "JSON.stringify(value)", true},
		{"awaited.ts", "name, row);", "name, await Promise.resolve(row));", true},
		{"cast.ts", "name, row);", "name, (row as Record<string, unknown>));", true},
		{"rest.ts", "[name, row]", "[name, ...row]", false},
		{"restEntry.ts", "[key, value]: [string, any]", "...[key, value]: [any, any, unknown]", false},
		{"converted.ts", "name, row);", "name, Boolean(row));", false},
		{"nested.ts", "name, row);", "name, await Promise.resolve(Boolean(row)));", false},
		{"indirect.ts", "this.convert(name, row);", "const transform = async (item: unknown) => ({item}); this.convert(name, await transform(row));", false},
		{"shadowResolve.ts", "this.convert(name, row);", "const Promise = {resolve: Boolean}; this.convert(name, await Promise.resolve(row));", false},
		{"unchanged.ts", "const [name, row]", "let [name, row]", true},
		{"replaced.ts", "const [name, row] of Object.entries(rows)) {", "let [name, row] of Object.entries(rows)) { row = false;", false},
		{"dictionary.ts", "input: any", "input: Record<string, unknown>", true},
		{"fixed.ts", "name, row);", "name, {a: 1});", false},
		{"wrapped.ts", "name, row);", "name, {a: row});", false},
		{"shape.ts", "input: any", "input: {a: number; b: string}", false},
		{"width.ts", "return Object", "if (Object.keys(input).length > 4) return input; return Object", false},
		{"skip.ts", "return {...acc, [key]: value};", "return acc;", false},
		{"reset.ts", "return {...acc, [key]: value};", "return {};", false},
		{"constant.ts", "[key]: value ?", "['x']: value ?", false},
		{"reassign.ts", "if (kind", "key = kind; if (kind", false},
		{"helper.ts", "JSON.parse(value)", "String(value)", false},
		{"shadow.ts", "return Object", "const JSON = {parse: String}; return Object", false},
		{"seed.ts", "}, {});", "}, {old: 0});", false},
	}
	files := make(map[string]string)
	for _, sample := range cases {
		fixture := strings.Replace(source, sample.before, sample.after, 1)
		if sample.before != "" && fixture == source {
			t.Fatalf("%s fixture unchanged", sample.file)
		}
		// Keep each case within its own caller budget.
		method := "convert" + strings.TrimSuffix(sample.file, ".ts")
		files[sample.file] = strings.ReplaceAll(fixture, "convert(", method+"(")
	}
	project := testprogram.New(t, files)
	for _, sample := range cases {
		file := project.File(t, sample.file)
		for _, proofOnly := range []bool{false, true} {
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
			context.Scan.ProofOnlyRules = map[string]bool{reduceRuleID: proofOnly}
			confirmed := 0
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				if report.RuleID == reduceRuleID && report.Details != nil && report.Details.String("confidenceReason") == evidence.CopiedPrefix {
					confirmed++
				} else if proofOnly {
					t.Errorf("%s: unexpected unconfirmed report", sample.file)
				}
			}
			tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
				if ast.IsCallExpression(node) {
					checkCollectionCall(context, node)
				}
			})
			if (confirmed == 1) != sample.confirmed {
				t.Errorf("%s proofOnly=%v: got %d confirmations, want confirmed=%t", sample.file, proofOnly, confirmed, sample.confirmed)
			}
		}
	}
}
