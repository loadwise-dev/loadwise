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

func TestReduceRowHandlerBatches(t *testing.T) {
	const source = `
		import { handlers } from './handlers';
		type Row = { kind: string; args: string[] };
		export function validate(rows: Row[], other: Row) {
			return rows.reduce((acc, row) => {
				const run = handlers[row.kind];
				if (!run) return acc;
				const batch = run(...row.args);
				return [...acc, ...batch];
			}, [] as string[]);
		}`
	samples := []struct {
		file, before, after string
		confirmed           bool
	}{
		{"dispatch.ts", "", "", true},
		{"direct.ts", "...batch", "...handlers[row.kind](...row.args)", true},
		{"constant.ts", "handlers[row.kind]", "handlers['fixed']", false},
		{"other.ts", "handlers[row.kind]", "handlers[other.kind]", false},
		{"fixed.ts", "rows.reduce", "[other, other].reduce", false},
		{"default.ts", "rows: Row[]", "rows: Row[] = []", false},
		{"capped.ts", "return rows", "rows = rows.slice(0, 2); return rows", false},
		{"mutated.ts", "return [...acc", "batch.length = 0; return [...acc", false},
		{"alias.ts", "return [...acc", "const alias = batch; alias.pop(); return [...acc", false},
		{"reset.ts", "if (!run) return acc", "if (!run) return []", false},
	}
	files := map[string]string{"handlers.ts": "export declare const handlers: Record<string, (...args: string[]) => string[]>;"}
	for _, sample := range samples {
		files[sample.file] = strings.Replace(source, sample.before, sample.after, 1)
	}
	project := testprogram.New(t, files)
	for _, sample := range samples {
		file := project.File(t, sample.file)
		for _, proofOnly := range []bool{false, true} {
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
			context.Scan.ProofOnlyRules = map[string]bool{reduceRuleID: proofOnly}
			confirmed := false
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				if report.RuleID == reduceRuleID && report.Details != nil && report.Details.String("confidenceReason") == evidence.CopiedPrefix {
					confirmed = true
				} else if proofOnly {
					t.Errorf("%s: unexpected unconfirmed report", sample.file)
				}
			}
			tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
				if ast.IsCallExpression(node) {
					checkCollectionCall(context, node)
				}
			})
			if confirmed != sample.confirmed {
				t.Errorf("%s proofOnly=%v: got confirmed=%v, want %v", sample.file, proofOnly, confirmed, sample.confirmed)
			}
		}
	}
}
