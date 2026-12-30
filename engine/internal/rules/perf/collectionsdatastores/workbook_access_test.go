package collectionsdatastores

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestWorkbookStaticMembers(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/exceljs/package.json": `{"name":"exceljs","types":"index.d.ts"}`,
		"node_modules/exceljs/index.d.ts":   `export class Workbook { xlsx: { load(bytes: Uint8Array): Promise<Workbook> }; }`,
		"upload.ts": `
			import { Workbook } from "exceljs";
			declare const book: Workbook;
			declare const other: { xlsx: { load(bytes: Uint8Array): Promise<void> } };
			declare const format: string;
			declare function change(input: Uint8Array): void;
			async function analyze(bytes: Uint8Array, upload: {buffer: Uint8Array}) {
				await book.xlsx.load(bytes);
				await book['xlsx']['load'](bytes);
				change(bytes);
				await book['xlsx'].load(bytes);
				await book.xlsx.load(upload.buffer);
				await book['xlsx' as const].load(upload['buffer']);
			}
			async function ignore(bytes: Uint8Array, otherBytes: Uint8Array) {
				await book.xlsx.load(bytes);
				await book['xlsx'].load(otherBytes);
				await book[format].load(bytes);
				await other['xlsx'].load(otherBytes);
				await other['xlsx'].load(otherBytes);
			}
		`,
	})
	file := project.File(t, "upload.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	var reports []string
	context.Reporter = func(context *rule.Context, report rule.Report) {
		reports = append(reports, context.NodeText(report.Node))
	}
	CheckWorkbookDecodes(file, context)
	want := []string{"book['xlsx']['load'](bytes)", "book['xlsx' as const].load(upload['buffer'])"}
	if !slices.Equal(reports, want) {
		t.Fatalf("repeated decode calls = %v, want %v", reports, want)
	}
}
