package coreresource

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	ruleproof "github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestPipeFromQueryCursor(t *testing.T) {
	const controller = `import { Reports } from "./index.js";
import { Get } from "@nestjs/common";
export class Controller {
  constructor(private reports: Reports) {}
  @Get("download") download(res: any) { this.reports.csv().pipe(res); }
}`
	const service = `import { Readable as Source } from "node:stream";
import { Rows } from "./rows.js";
class Base { constructor(protected rows: Rows) {} }
export class Reports extends Base {
  csv(): Source {
    const records = this.rows.cursor();
    async function* generate() {
      yield "header";
      for await (const row of records) { yield row.name; }
    }
    return Source.from(generate());
  }
}`
	const repository = `import { type Kysely } from "kysely";
import { document } from "./metadata.js";
export class Rows {
  constructor(private db: Kysely<any>) {}
  @document() cursor() {
    return this.db.selectFrom("records").select("name").where("valid", "=", true).orderBy("id").stream();
  }
}`
	const metadata = `import { SetMetadata } from "@nestjs/common";
export const document = () => SetMetadata("docs", true);`
	const iteration = "for await (const row of records) { yield row.name; }"
	const pipe = "this.reports.csv().pipe(res);"
	const listen = `res.once("pipe", source => source.on("error", console.error)); `
	const base = "class Base { constructor(protected rows: Rows) {} }"
	const emptyRows = `class EmptyRows extends Rows { override async *cursor() {} }
declare const database: any;
`
	for _, sample := range []struct {
		name, before, after string
		confirmed           bool
	}{
		{"source imports without installed types", "", "", true},
		{"legacy stream specifier", `from "node:stream"`, `from "stream"`, true},
		{"no header", `yield "header";`, "", true},
		{"direct method", "@document()", "", true},
		{"typed cursor callback", "csv(): Source {\n    const records = this.rows.cursor()",
			`csv(read: Rows["cursor"] = async function* () {}): Source { const records = read()`, false},
		{"typed source callback", "download(res: any) { this.reports.csv()",
			`download(res: any, open: Reports["csv"]) { open()`, false},
		{"replaced source method", "this.reports.csv().pipe(res)",
			`this.reports.csv = () => fallback(); this.reports.csv().pipe(res)`, false},
		{"replaced cursor method", "export class Reports extends Base {",
			`export class Reports extends Base { reset() { this.rows.cursor = async function* () {}; }`, false},
		{"initialized original cursor", base,
			`declare const database: any; class Base { readonly rows: Rows = new Rows(database); }`, true},
		{"initializer overrides cursor", base,
			emptyRows + `class Base { readonly rows: Rows = new EmptyRows(database); }`, false},
		{"cast masks overriding cursor", base,
			emptyRows + `class Base { readonly rows = new EmptyRows(database) as Rows; }`, false},
		{"receiver reassigned", base,
			emptyRows + `class Base { constructor(protected rows: Rows) { this.rows = new EmptyRows(database); } }`, false},
		{"local receiver rebound through cast", "this.reports.csv().pipe(res)",
			`class EmptyReports extends Reports { override csv() { return res.emptyStream; } }
    let reports = this.reports;
    reports = new EmptyReports(res.rows) as Reports;
    reports.csv().pipe(res)`, false},
		{"getter supplies an overriding cursor", base,
			emptyRows + `class Base {
  constructor(private empty: EmptyRows) {}
  protected get rows(): Rows { return this.empty; }
}`, false},
		{"bracket cursor write in base constructor", "constructor(protected rows: Rows) {}",
			`constructor(protected rows: Rows) { this.rows["cursor"] = async function* () {}; }`, false},
		{"bracket source write", "this.reports.csv().pipe(res)",
			`this.reports[("csv" as const)] = () => fallback(); this.reports.csv().pipe(res)`, false},
		{"different receiver bracket write", "constructor(protected rows: Rows) {}",
			`constructor(protected rows: Rows) { const other = { cursor() {} }; other["cursor"] = () => {}; }`, true},
		{"different property bracket write", "constructor(protected rows: Rows) {}",
			`constructor(protected rows: Rows) { this.rows["toString"] = () => "rows"; }`, true},
		{"unrelated method write", "this.reports.csv().pipe(res)",
			`const other = { csv() {} }; other.csv = () => {}; this.reports.csv().pipe(res)`, true},
		{"fixed iterable", "this.rows.cursor()", `[{ name: "one" }]`, false},
		{"catch in producer", iteration, "try { " + iteration + " } catch { return; }", false},
		{"another iterator", "of records", "of []", false},
		{"unrelated stream", "Source.from(generate())", "Source.from([])", false},
		{"local handler", "Source.from(generate())", `Source.from(generate()).on("error", console.error)`, false},
		{"route handler", "csv().pipe", `csv().on("error", console.error).pipe`, false},
		{"constant error event", pipe, `const event = "error"; this.reports.csv().on(event, console.error).pipe(res);`, false},
		{"constant data event", pipe, `const event = "data"; this.reports.csv().on(event, console.log).pipe(res);`, true},
		{"unknown event", pipe, `this.reports.csv().on(res.event, console.error).pipe(res);`, false},
		{"destination handles source", pipe, listen + pipe, false},
		{"destination handles source in block", pipe,
			`res.on("pipe", source => { source.once("error", console.error); }); ` + pipe, false},
		{"late destination listener", pipe, pipe + listen, true},
		{"another destination", pipe,
			`const other = res.other; other.once("pipe", source => source.on("error", console.error)); ` + pipe, true},
		{"another callback receiver", pipe, `res.once("pipe", source => res.on("error", console.error)); ` + pipe, true},
		{"another destination event", pipe, `res.once("unpipe", source => source.on("error", console.error)); ` + pipe, true},
		{"another source event", pipe, `res.once("pipe", source => source.on("data", console.log)); ` + pipe, true},
		{"opaque decorator", "SetMetadata(\"docs\", true)", "unknownDecorator()", false},
		{"local stream re-export", `from "node:stream"`, `from "./lookalike.js"`, false},
		{"different stream export", "Readable as Source", "Writable as Source", false},
		{"local client re-export", `from "kysely"`, `from "./lookalike.js"`, false},
		{"cursor transformed", ".stream()", ".recover().stream()", false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			files := map[string]string{
				"controller.ts": controller,
				"reports.ts":    service,
				"index.ts":      `export { Reports } from "./reports.js";`,
				"rows.ts":       repository,
				"metadata.ts":   metadata,
				"lookalike.ts":  `export { Readable, Kysely } from "./local.js";`,
				"local.ts":      `export class Readable { static from(input: any): any {} } export class Kysely<T> { selectFrom(table: string): any {} }`,
			}
			if sample.before != "" {
				changed := false
				for name, text := range files {
					files[name] = strings.Replace(text, sample.before, sample.after, 1)
					changed = changed || files[name] != text
				}
				if !changed {
					t.Fatal("control did not modify the fixture")
				}
			}
			project := testprogram.New(t, files)
			file := project.File(t, "controller.ts")
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
			confirmed := false
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				confirmed = report.Details != nil
				if confirmed {
					reason := report.Details.String("confidenceReason")
					if report.Details.String("confidence") != "confirmed" || reason == "" || reason != ruleproof.CursorStreamCrash {
						t.Errorf("expected confirmed cursor evidence, got %q", reason)
					}
				}
			}
			for _, node := range tsx.Preorder(file) {
				if ast.IsCallExpression(node) {
					checkPipe(node, context)
				}
			}
			if confirmed != sample.confirmed {
				t.Fatalf("confirmed = %t, want %t", confirmed, sample.confirmed)
			}
		})
	}
}
