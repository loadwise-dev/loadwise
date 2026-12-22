package checkrun

import (
	"strings"
	"testing"
)

func workbookReader(method, sheet, extra string) string {
	return "private async " + method + `(file: Upload) {
    try {
      const Excel = await import('exceljs');
      const book = new Excel.Workbook();
      await book.xlsx.load(file.buffer);
      const result = book.getWorksheet('` + sheet + `');
      ` + extra + `
      return result.name;
    } catch {
      return 'fallback';
    }
  }`
}

func workbookProgram(secondSheet, extra string) string {
	return "type Upload = { buffer: Uint8Array };\nexport class Reader {\n  " + workbookReader("first", "Users", "") +
		"\n  " + workbookReader("second", secondSheet, extra) + `
  async run(file: Upload) {
    const first = await this.first(file);
    const second = await this.second(file);
    return [first, second];
  }
}`
}

func workbookFindings(t *testing.T, source string) []previewedFinding {
	t.Helper()
	return previewedFindings(t, "repeated-workbook-decode", map[string]string{
		"app.ts": source,
		"node_modules/exceljs/package.json": `{"name":"exceljs","main":"index.js","types":"index.d.ts",` +
			`"exports":{".":{"types":"./index.d.ts","default":"./index.js"}}}`,
		"node_modules/exceljs/index.d.ts": "export class Workbook { xlsx: { load(bytes: Uint8Array): Promise<void> }; " +
			"getWorksheet(name: string): { name: string } }",
	})
}

// The shared decode lives for one call, keeps each reader's catch and loads again after a failed load.
func TestSharedWorkbookFixKeepsCatchesAndRetriesFailedLoads(t *testing.T) {
	findings := workbookFindings(t, workbookProgram("Orders", ""))
	if len(findings) != 1 || findings[0].Fix == nil || !findings[0].Fix.RequiresReview {
		t.Fatalf("%+v", findings)
	}
	after := afterTexts(findings[0])
	// The cache is filled only after a successful load, so a reader after a failed load decodes again.
	for _, want := range []string{"await this.first(file, workbookCache);", "await this.second(file, workbookCache);",
		"const workbookCache: { workbook?: import('exceljs').Workbook } = {};",
		"if (!workbookCache.workbook) {\nawait book.xlsx.load(file.buffer);\nworkbookCache.workbook = book;"} {
		if !strings.Contains(after, want) {
			t.Errorf("%q is missing:\n%s", want, after)
		}
	}
}

func TestSharedWorkbookFixIsWithheld(t *testing.T) {
	dynamic := strings.ReplaceAll(workbookProgram("Orders", ""), "const Excel = await import", "const other = 1; const Excel = await import")
	dynamic = strings.ReplaceAll(dynamic, "new Excel.Workbook()", "new (Excel.Workbook)()")
	for name, source := range map[string]string{
		"shared worksheet":    workbookProgram("Users", ""),
		"worksheet mutation":  workbookProgram("Orders", "result.name = 'changed';"),
		"dynamic constructor": dynamic,
	} {
		findings := workbookFindings(t, source)
		if len(findings) == 0 || findings[0].Fix != nil {
			t.Errorf("%s: %+v", name, findings)
		}
	}
}
