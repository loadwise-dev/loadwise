package requestnode2

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type stringifyFS struct {
	vfs.FS
	program *rule.Program
}

func (files *stringifyFS) LoadwiseScan() *rule.Scan       { return files.program.Scan }
func (files *stringifyFS) LoadwiseProgram() *rule.Program { return files.program }

func TestJsonLiteralListInLoop(t *testing.T) {
	const list = "[1, 2, 3, 4, 5, 6, 7, 8, 9]"
	const save = "save({id: row, encoded: JSON.stringify(choices)});"
	const source = `
		const choices = ` + list + `;
		declare function save(record: object): void;
		export function update(rows: number[]) {
			for (const row of rows) {
				if (!row) continue;
				save({id: row, encoded: JSON.stringify(choices)});
			}
		}`
	cases := []struct {
		file, before, after string
		confirmed           bool
	}{
		{"stable.ts", "", "", true},
		{"migrations/shared.ts", "export function", "JSON.stringify(choices); export function", true},
		{"return.ts", save, "if (row > 1) return JSON.stringify(choices);", false},
		{"returnLater.ts", save, save + " return;", false},
		{"break.ts", save, "if (row > 1) { " + save + " break; }", false},
		{"throw.ts", save, save + " throw new Error();", false},
		{"instanceField.ts", save, "class Row { encoded = JSON.stringify(choices); }", false},
		{"staticField.ts", save, "class Row { static encoded = JSON.stringify(choices); }", true},
		{"conditionalExit.ts", save, save + " if (row > 1) return;", true},
		{"continue.ts", save, save + " if (row > 1) continue; break;", true},
		{"switch.ts", save, "switch (row) { case 1: " + save + " break; }", true},
		{"caught.ts", save, "try { " + save + " throw new Error(); } catch { continue; }", true},
		{"tiny.ts", list, "[1, 2]", false},
		{"nested.ts", list, "[{},2,3,4,5,6,7,8,9]", false},
		{"spread.ts", list, "[...[1],2,3,4,5,6,7,8,9]", false},
		{"mutated.ts", "save({", "choices.push(row); save({", false},
		{"aliased.ts", "save({", "const other = choices; other.length = 0; save({", false},
		{"escaped.ts", "save({", "save({choices}); save({", false},
		{"exported.ts", "const choices", "export const choices", false},
		{"reexported.ts", "export function", "export {choices}; export function", false},
		{"replacer.ts", "stringify(choices)", "stringify(choices, (_, v) => v)", false},
		{"overridden.ts", "export function", "JSON.stringify = () => ''; export function", false},
		{"shadowed.ts", "rows: number[]", "rows: number[], JSON: { stringify(v: unknown): string }", false},
		{"perItem.ts", "stringify(choices)", "stringify(row)", false},
		{"fixed.ts", "of rows", "of [1,2]", false},
		{"sliced.ts", "of rows", "of rows.slice(0, 2)", false},
		{"bounded.ts", "rows: number[]", "rows: [number]", false},
		{"seed.ts", "", "", false},
	}
	files := make(map[string]string)
	for _, sample := range cases {
		files[sample.file] = strings.Replace(source, sample.before, sample.after, 1)
	}
	project := testprogram.New(t, files)
	fileSystem := &stringifyFS{FS: project.FS, program: project.Engine}
	project.Engine.FS = fileSystem
	project.Engine.Scan.FS = fileSystem
	const ruleID = "json-stringify-in-loop"
	for _, sample := range cases {
		file := project.File(t, sample.file)
		for _, proofOnly := range []bool{false, true} {
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
			context.Scan.ProofOnlyRules = map[string]bool{ruleID: proofOnly}
			reports, confirmed := 0, 0
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				reports++
				if report.Details != nil && report.Details.String("confidenceReason") == evidence.RepeatedLiteralList && report.ContextualReason == "" {
					confirmed++
				}
			}
			tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
				if ast.IsCallExpression(node) {
					checkJsonStringifyInLoop(node, context, &phase5ChecksForFile{cliChecked: true})
				}
			})
			if (confirmed == 1) != sample.confirmed || proofOnly && reports != confirmed || !proofOnly && sample.file == "tiny.ts" && reports != 1 {
				t.Errorf("%s proofOnly=%v: got %d reports, %d confirmed, want confirmed=%v", sample.file, proofOnly, reports, confirmed, sample.confirmed)
			}
		}
	}
}
