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

func TestJSONParseDoesNotUseNextRouteContextAsResponse(t *testing.T) {
	const route = "app/api/route.ts"
	const text = `export async function POST(request: Request, res: { params: Promise<{}> }) {
  const body = await request.text();
  const payload = JSON.parse(body);
  return Response.json(payload);
}`
	project := sourcetest.NewProject(t, Builders(), map[string]string{route: text})
	if fix := project.Build(t, "json-parse-unguarded", route, "JSON.parse"); fix != nil {
		t.Fatal("Next.js route context cannot send an Express error response")
	}
}

func TestJSONParseKeepsCommentsOrDeclinesTheRewrite(t *testing.T) {
	const rule = "json-parse-unguarded"
	for _, declaration := range []string{
		"const /* original */ body = JSON.parse(req.body);",
		"const body = /* preserve decimals */ JSON.parse(req.body);",
		"const body: Payload = /* preserve decimals */ JSON.parse(req.body);",
		"const body = JSON.parse(req.body) /* before semicolon */;",
	} {
		text := "function handle(req, res) {\n  " + declaration + "\n  save(body);\n}\n"
		project := sourcetest.NewProject(t, Builders(), map[string]string{"a.ts": text})
		if project.Build(t, rule, "a.ts", "JSON.parse") != nil {
			t.Errorf("unexpected rewrite of %s", declaration)
		}
	}
	text := "function handle(req, res) {\n  const body: { /* type */ id: string } = JSON.parse(/* input */ req.body); // keep\n  save(body);\n}\n"
	project := sourcetest.NewProject(t, Builders(), map[string]string{"a.ts": text})
	fix := project.Build(t, rule, "a.ts", "JSON.parse")
	if fix == nil {
		t.Fatal("expected a rewrite when all comments can be retained")
	}
	got := applied(text, fix.Edits)
	for _, comment := range []string{"/* type */", "/* input */", "// keep"} {
		if strings.Count(got, comment) != 1 {
			t.Errorf("expected one copy of %q in %s", comment, got)
		}
	}
}

func reader(name string, sheet string) string {
	return "  private async " + name + "(file: Upload) {\n    const ExcelJS = await import('exceljs');\n    const workbook = new ExcelJS.Workbook();\n    await workbook.xlsx.load(file.buffer);\n    return workbook.getWorksheet('" + sheet + "');\n  }\n"
}

func TestWorkbookPairAfterNonASCIIText(t *testing.T) {
	text := "class Importer {\n  async run(file: Upload) {\n    const résumé = await this.users(file);\n    const orders = await this.orders(file);\n    return [résumé, orders];\n  }\n" +
		reader("users", "Users") + reader("orders", "Orders") + "}\n"
	lines := strings.Split(text, "\n")
	usersColumn := len([]rune(lines[2][:strings.Index(lines[2], "this.users")])) + 1
	ordersColumn := strings.Index(lines[3], "this.orders") + 1
	related := func(line, column int) jsv.Member {
		return jsv.Member{Key: "related", Value: []any{jsv.NewObject(
			jsv.Member{Key: "file", Value: "a.ts"},
			jsv.Member{Key: "line", Value: float64(line)},
			jsv.Member{Key: "column", Value: float64(column)},
		)}}
	}
	project := sourcetest.NewProject(t, Builders(), map[string]string{"a.ts": text})
	const rule = "repeated-workbook-decode"
	fix := project.Build(t, rule, "a.ts", "this.orders", related(3, usersColumn))
	if fix == nil || !strings.Contains(applied(text, fix.Edits), "await this.users(file, workbookCache);") {
		t.Fatalf("fix: %+v", fix)
	}
	if project.Build(t, rule, "a.ts", "this.users", related(4, ordersColumn)) != nil {
		t.Error("a later related location would declare the cache after its first use")
	}
	if project.Build(t, rule, "a.ts", "this.orders", related(2, len(lines[1])+1+usersColumn)) != nil {
		t.Error("a column beyond its line must not select a reader on the next line")
	}
}
