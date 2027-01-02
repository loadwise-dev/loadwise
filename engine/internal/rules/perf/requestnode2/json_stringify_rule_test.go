package requestnode2

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestStringifyRowKeysAndProjections(t *testing.T) {
	const source = `
	type Entry = { key: string; label: string };
	type Row = { id: string; amount: number; tags?: Entry[]; payload: object };
	declare const rows: Row[], shared: Row, tags: Entry[], history: Row[];
	declare function replacer(key: string, value: unknown): unknown;
	for (const row of rows) {
		const key = JSON.stringify([row.id, row.amount > 0]);
		const translated = JSON.stringify((row.tags ?? []).map(tag => ({ label: tag.label })));
		const lookup = JSON.stringify([row.id, shared.id]);
		const large = JSON.stringify([row.id, row.payload]);
		const clone = JSON.parse(JSON.stringify([row.id]));
		const wrapped = JSON.parse((JSON.stringify([row.amount])));
		const custom = JSON.stringify([row.id, true], replacer);
		const invariant = JSON.stringify(tags.map(tag => tag.key));
		const duplicate = JSON.stringify((row.tags ?? []).map(() => shared));
		const pending = JSON.stringify((row.tags ?? []).map(async tag => tag.key));
		history.push(row);
		const growing = JSON.stringify(history);
	}
	const entries = new Map(rows.map(row => [JSON.stringify([row.id, row.amount]), row]));
	`
	wantContext := []string{
		"[row.id, row.amount > 0]",
		"(row.tags ?? []).map(tag => ({ label: tag.label }))",
		"[row.id, row.amount]",
	}
	wantWarnings := []string{
		"[row.id, shared.id]", "[row.id, row.payload]", "[row.id]", "[row.amount]", "[row.id, true]",
		"tags.map(tag => tag.key)", "(row.tags ?? []).map(() => shared)", "(row.tags ?? []).map(async tag => tag.key)",
		"history",
	}
	checkStringifyReports(t, "rows.ts", source, wantContext, wantWarnings)
}

func TestStringifyItemProjectionsAndDestructuredPairs(t *testing.T) {
	const source = `
	type Entry = { id: string };
	type Row = { tags: Entry[]; variant: { request: object; response: object } };
	declare const rows: Row[], allRecipients: Entry[], shared: Row;
	for (const item of rows) {
		const { variant } = item;
		const { request, response } = variant;
		const { request: fallback = allRecipients } = variant;
		let { response: mutable } = variant;
		mutable = allRecipients;
		const mapped = JSON.stringify(item.tags["map"](tag => tag.id));
		const wrapped = JSON.stringify((item.tags.map)((tag => tag.id)));
		const independent = JSON.stringify(shared.tags["map"](tag => tag.id));
		const pair = JSON.stringify({ request, response });
		const mixed = JSON.stringify({ request, allRecipients });
		const defaults = JSON.stringify({ request, fallback });
		const reassigned = JSON.stringify({ request, mutable });
		const clone = JSON.parse(JSON.stringify({ request, response }));
		const growing = JSON.stringify(allRecipients);
	}
	`
	checkStringifyReports(t, "item.ts", source, []string{
		`item.tags["map"](tag => tag.id)`, "(item.tags.map)((tag => tag.id))", "{ request, response }",
	}, []string{
		`shared.tags["map"](tag => tag.id)`, "{ request, allRecipients }", "{ request, fallback }",
		"{ request, mutable }", "{ request, response }", "allRecipients",
	})
}

func TestStringifyRowClones(t *testing.T) {
	const source = `
 declare const rows: object[], constantValue: object;
 for (const row of rows) {
   const clone = JSON.parse(JSON.stringify(row));
   const wrapped = (JSON).parse((JSON.stringify(row)));
   const variant = JSON['parse'](JSON['stringify'](row));
   const fixed = JSON.parse(JSON.stringify(constantValue));
   const tuple = JSON.parse(JSON.stringify([row]));
 }
 `
	checkStringifyReports(t, "cloner.ts", source, []string{"row", "row", "row"}, []string{"constantValue", "[row]"})
}

func TestStringifyMigrationValues(t *testing.T) {
	const source = `
	declare const shared: string[], rows: { id: number; data?: string }[];
	for (const row of rows) {
		const items = row.data ? JSON.parse(row.data) : [];
		const updated = [...items, { type: "new" }];
		let data;
		if (row.data) data = { id: row.id, items };
		else data = { id: row.id };
		save({ encoded: Buffer.from(JSON.stringify(data), "utf8") });
		save({ encoded: JSON.stringify(pack(updated)) });
		db.execute("update records set data = ?", [JSON.stringify([...items, row.id])]);
		save({ encoded: JSON.stringify(shared) });
		save({ encoded: JSON.stringify([...shared, row.id]) });
		save({ encoded: Buffer.from(JSON.stringify(shared)) });
	}
	`
	checkStringifyReports(t, "migrations/update.ts", source,
		[]string{"data", "pack(updated)", "[...items, row.id]"},
		[]string{"shared", "[...shared, row.id]", "shared"})
}

func checkStringifyReports(t *testing.T, file, source string, wantContext, wantWarnings []string) {
	t.Helper()
	// The review path resolver needs a project marker to retain migrations/
	// on a virtual filesystem without a process working directory.
	project := testprogram.New(t, map[string]string{file: source, "package.json": "{}"})
	main := project.File(t, file)
	context := rule.NewContext(project.Engine.Scan, project.Engine, main, "perf")
	var contextual, warnings []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		value := context.NodeText(tsx.Arguments(report.Node)[0])
		if report.ContextualReason != "" {
			contextual = append(contextual, value)
		} else {
			warnings = append(warnings, value)
		}
	}
	tsx.ForEachDescendant(main.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			checkJsonStringifyInLoop(node, context, &phase5ChecksForFile{cliChecked: true})
		}
	})
	if !slices.Equal(contextual, wantContext) || !slices.Equal(warnings, wantWarnings) {
		t.Errorf("contextual = %q, warnings = %q", contextual, warnings)
	}
}

func TestTinyConstantLiteralNodeLimit(test *testing.T) {
	for _, example := range []struct {
		source string
		tiny   bool
	}{
		{"[1,2,3,4,5,6,7]", true},
		{"[1,2,3,4,5,6,7,8]", false},
		{"{['']: [1,2,3,4,5,6]}", true},
		{"{['']: [1,2,3,4,5,6,7]}", false},
		{"{[dynamic]: false}", false},
		{"[1,,2]", false},
		{"true", false},
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/literal.ts", Path: "/literal.ts"}, "("+example.source+");", core.ScriptKindTS)
		expression := file.Statements.Nodes[0].Expression()
		if got := isTinyConstantLiteral(expression); got != example.tiny {
			test.Errorf("isTinyConstantLiteral(%s) = %v, want %v", example.source, got, example.tiny)
		}
	}
}

func TestStringifyControlFlow(test *testing.T) {
	for _, example := range []struct {
		source                       string
		setup, escaping, endingCatch bool
	}{
		{"for (let value = JSON.stringify(x);;);", true, false, false},
		{"for (let value of JSON.stringify(x)) {}", true, false, false},
		{"for (;;) throw JSON.stringify(x);", false, true, false},
		{"for (;;) try { throw JSON.stringify(x); } catch {}", false, false, false},
		{"for (;;) try {} catch { JSON.stringify(x); return; }", false, false, true},
		{"for (;;) try {} catch { if (retry) continue; JSON.stringify(x); return; }", false, false, false},
		{"items.map(async item => { throw JSON.stringify(item); });", false, false, false},
		{"items.map(item => { throw JSON.stringify(item); });", false, true, false},
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/loop.ts", Path: "/loop.ts"}, example.source, core.ScriptKindTS)
		var call *ast.Node
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) && tsx.Text(file, node.Expression()) == "JSON.stringify" {
				call = node
			}
		})
		if call == nil {
			test.Fatalf("missing stringify call in %s", example.source)
		}
		loop := requestsql.EnclosingLoop(call)
		if loop == nil {
			test.Fatalf("missing loop in %s", example.source)
		}
		if runsOncePerLoop(call, loop) != example.setup || isEscapingThrow(call, loop) != example.escaping || inLoopEndingCatch(call, loop) != example.endingCatch {
			test.Errorf("unexpected loop control flow in %s", example.source)
		}
	}
}
