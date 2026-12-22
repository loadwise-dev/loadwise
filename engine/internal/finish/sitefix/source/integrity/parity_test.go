package integrity

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func TestJSONParseIgnoresJSDocTypes(t *testing.T) {
	text := "/**\n * @returns {void}\n */\nfunction handle(req, res) {\n  /** @type {{ id: string }} */\n  const body = JSON.parse(req.body);\n  save(body);\n}\n"
	want := strings.Replace(text, "const body = JSON.parse(req.body);", "let body;\n  try {\n    body = JSON.parse(req.body);\n  } catch {\n    res.status(400).json({ error: 'Invalid JSON' });\n    return;\n  }", 1)
	fix := sourcetest.NewProject(t, Builders(), map[string]string{"a.js": text}).Build(t, "json-parse-unguarded", "a.js", "JSON.parse")
	wantText(t, text, fix, want)
}

func reader(name string, sheet string) string {
	return "  private async " + name + "(file: Upload) {\n    const ExcelJS = await import('exceljs');\n    const workbook = new ExcelJS.Workbook();\n    await workbook.xlsx.load(file.buffer);\n    return workbook.getWorksheet('" + sheet + "');\n  }\n"
}

func TestWorkbookPairAfterNonASCIIText(t *testing.T) {
	text := "class Importer {\n  async run(file: Upload) {\n    const résumé = await this.users(file);\n    const orders = await this.orders(file);\n    return [résumé, orders];\n  }\n" +
		reader("users", "Users") + reader("orders", "Orders") + "}\n"
	line := strings.Split(text, "\n")[2]
	column := len([]rune(line[:strings.Index(line, "this.users")])) + 1
	related := jsv.Member{Key: "related", Value: []any{jsv.NewObject(
		jsv.Member{Key: "file", Value: "a.ts"},
		jsv.Member{Key: "line", Value: float64(3)},
		jsv.Member{Key: "column", Value: float64(column)},
	)}}
	fix := sourcetest.NewProject(t, Builders(), map[string]string{"a.ts": text}).Build(t, "repeated-workbook-decode", "a.ts", "this.orders", related)
	if fix == nil || !strings.Contains(applied(text, fix.Edits), "await this.users(file, workbookCache);") {
		t.Fatalf("fix: %+v", fix)
	}
}
