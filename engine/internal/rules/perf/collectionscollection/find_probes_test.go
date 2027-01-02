package collectionscollection

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestRepeatedSearch(t *testing.T) {
	const source = `
	type Row = { id: string }
	function join(items: Row[], records: Row[]) {
		return items.map(item => ({ id: records.find(row => row.id === item.id)?.id }));
	}
	function guarded(items: Row[], records: Row[]) {
		return items.map(item => item.id && records.find(row => row.id === item.id));
	}
	function short(items: Row[], records: Row[]) {
		return items.some(item => records.find(row => row.id === item.id));
	}`
	project := testprogram.New(t, map[string]string{"probe.ts": source})
	file := project.File(t, "probe.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	var confirmed []int
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		if report.Details != nil && report.Details.String("confidenceReason") == evidence.RepeatedSearch {
			confirmed = append(confirmed, tsx.ECMALine(file, report.Node.Pos())+1)
		}
	}
	tsx.ForEachDescendant(file.AsNode(), func(call *ast.Node) {
		if ast.IsCallExpression(call) && ast.IsPropertyAccessExpression(call.Expression()) {
			CheckFind(call, context)
		}
	})
	if fmt.Sprint(confirmed) != "[4]" {
		t.Fatalf("expected only the direct projection to be confirmed, got %v", confirmed)
	}
}

func TestRepeatedSearchAtStartOfFilter(t *testing.T) {
	const lookup = "const match = records.find(row => row.id === key); "
	const head = "return keys.filter(key => { "
	const tail = "return !!match; });"
	const body = head + lookup + tail
	const parameters = "keys: string[], records: Row[]"
	const batch = parameters + ", seen: Set<string>"
	const exclude = "const missing = keys.filter(key => !seen.has(key)); "
	const join = "for (const key of missing) { " + lookup + "if (match) console.log(match.id); }"
	const selectRows = "const subset = rows.filter(row => row.kind !== 'plain'); "
	const probe = "return rows.filter(row => { const match = !!subset.find(other => row.id === other.id); return !match || row.active; });"
	const subsetInput = "rows: (Row & {kind: string})[]"
	const fill = "const rows: (Row & {kind: string})[] = []; for (const item of input) "
	const records = "input: Record<string, Row & {kind: string}>"
	const emptyRows = "const rows: (Row & {kind: string})[] = []; "
	const slots = "const slots = new Map<string, number>(); "
	const position = `
		const position = (key: string) => {
			let index = slots.get(key);
			if (index === undefined) {
				index = slots.size;
				slots.set(key, index);
			}
			return index;
		};`
	const entries = "for (const [key, item] of Object.entries(input)) { "
	const assign = "if (item.active) rows[position(key)] = item; } " + selectRows + probe
	const ordered = emptyRows + slots + position + entries + assign
	const pair = "rows: Row[], items: Row[]"
	const linked = "const linked = items.map(item => { return { item: item, ref: rows.find(row => { if (row.id !== item.id) return false; return true; }) || null }; }); "
	const missing = "const unmatched = rows.filter(row => { return !linked.find(entry => entry.ref === row); }).map(row => ({ item: row, ref: row })); "
	const reverse = linked + missing + "linked.push(...unmatched); return linked;"
	cases := []struct {
		name, parameters, body string
		confirmed              bool
	}{
		{"returned", parameters, body, true},
		{"reverse", pair, reverse, true},
		{"reverseDirect", pair, "const linked = items.map(item => ({ ref: rows.find(row => row.id === item.id) })); return rows.filter(row => !linked.find(entry => row === entry.ref));", true},
		{"reverseSame", pair, strings.Replace(reverse, "items.map", "rows.map", 1), false},
		{"reverseSliced", pair, strings.Replace(reverse, "items.map", "items.slice(0, 3).map", 1), false},
		{"reverseChanged", pair, linked + "linked.pop(); " + missing, false},
		{"reverseTruncated", pair, linked + "rows.length = 1; " + missing, false},
		{"reverseGuard", pair, strings.Replace(reverse, "return !linked", "return row.active && !linked", 1), false},
		{"reverseDefault", pair, strings.Replace(reverse, "filter(row =>", "filter((row = linked.pop()!.item) =>", 1), false},
		{"reverseClone", pair, strings.Replace(reverse, "entry.ref === row", "entry.ref === { ...row }", 1), false},
		{"reverseProperty", pair, strings.Replace(reverse, "entry.ref === row", "entry.ref?.id === row.id", 1), false},
		{"reverseConstant", pair, strings.Replace(reverse, "row.id !== item.id", "row.id !== 'one'", 1), false},
		{"reverseOtherField", pair, strings.Replace(reverse, "entry.ref", "entry.item", 1), false},
		{"subset", subsetInput, selectRows + probe, true},
		{"cappedSubset", subsetInput, "if (rows.length > 3) return []; " + selectRows + probe, false},
		{"builtSubset", "input: (Row & {kind: string})[]", "const rows: (Row & {kind: string})[] = []; for (const item of input) rows[Number(item.id)] = item; " + selectRows + probe, true},
		{"fixedSlot", "input: (Row & {kind: string})[]", "const rows: (Row & {kind: string})[] = []; for (const item of input) rows[0] = item; " + selectRows + probe, false},
		{"localConstant", "input: (Row & {kind: string})[]", fill + "{ const slot = 0; rows[slot] = item; } " + selectRows + probe, false},
		{"maskedSlot", "input: (Row & {kind: string})[]", fill + "rows[Number(item.id) & 1] = item; " + selectRows + probe, false},
		{"moduloSlot", "input: (Row & {kind: string})[]", fill + "{ const slot = Number(item.id) % 2; rows[slot] = item; } " + selectRows + probe, false},
		{"localIndex", "input: (Row & {kind: string})[]", fill + "{ const slot = Number(item.id); rows[slot] = item; } " + selectRows + probe, true},
		{"limitedKey", "input: (Row & {kind: string; slot: 0 | 1})[]", fill + "rows[item.slot] = item; " + selectRows + probe, false},
		{"mapPositions", records, ordered, true},
		{"resetRows", records, strings.Replace(ordered, "if (item.active)", "rows.length = 0; if (item.active)", 1), false},
		{"boundedRows", records, strings.Replace(ordered, "if (item.active)", "if (rows.length < 3)", 1), false},
		{"asyncPositions", records, strings.Replace(ordered, "const position =", "const position: any = async", 1), false},
		{"perCallPositions", records, emptyRows + strings.Replace(position, "let index", slots+"let index", 1) + entries + assign, false},
		{"perIterationPositions", records, emptyRows + entries + slots + position + assign, false},
		{"resetPositions", records, strings.Replace(ordered, "if (item.active)", "slots.clear(); if (item.active)", 1), false},
		{"cappedPositions", records, strings.Replace(ordered, "return index;", "return index % 2;", 1), false},
		{"fixedPositions", records, strings.Replace(ordered, "position(key)", "position('fixed')", 1), false},
		{"shortSubset", subsetInput, "const few = rows.slice(0, 2); " + strings.ReplaceAll(selectRows+probe, "rows.", "few."), false},
		{"changedSubset", subsetInput, selectRows + "subset.length = 1; " + probe, false},
		{"conditionalSubset", subsetInput, selectRows + strings.Replace(probe, "const match", "if (row.active) return true; const match", 1), false},
		{"modifiedKey", subsetInput, selectRows + strings.Replace(probe, "return !match", "row.id = ''; return !match", 1), false},
		{"sameDiscriminator", subsetInput, selectRows + strings.ReplaceAll(probe, ".id", ".kind"), false},
		{"stored", parameters, "const kept = keys.filter(key => { " + lookup + "if (!match) return false; return match.active; }); return kept;", true},
		{"guarded", parameters, head + "if (!key) return false; " + lookup + tail, false},
		{"boundedCall", parameters, "if (keys.length > 3) return []; " + body, false},
		{"fixedKeys", "keys: [string, string], records: Row[]", body, false},
		{"fixedRecords", "keys: string[], records: Row[] = [first]", body, false},
		{"reassigned", parameters, "records = records.slice(0, 2); " + body, false},
		{"callbackReassigned", parameters, head + lookup + "records = []; " + tail, false},
		{"matchedWrite", parameters, head + lookup + "if (match) match.id = ''; " + tail, false},
		{"lookupWrite", parameters, head + lookup + "records.pop(); " + tail, false},
		{"inputWrite", parameters, head + lookup + "keys.length = 0; " + tail, false},
		{"alias", parameters, head + lookup + "const other = records; other.splice(1); " + tail, false},
		{"callbackAlias", parameters, "return keys.filter((key, index, all) => { " + lookup + "all.pop(); " + tail, false},
		{"sameInput", "keys: Row[]", "return keys.filter(key => { const match = keys.find(row => row.id === key.id); " + tail, false},
		{"recordPair", "keys: Row[], records: Row[]", head + "const match = records.find(row => row.id === key.id); " + tail, false},
		{"constantProbe", parameters, head + "const match = records.find(row => row.id === first.id); " + tail, false},
		{"missingKeys", batch, exclude + join, true},
		{"afterRead", batch + ", repo: {find(query: unknown): string[]}", "const found = repo.find({id: {in: keys}}); " + exclude + join, true},
		{"customSet", parameters + ", seen: {has(key: string): boolean}", exclude + join, false},
		{"positiveSet", batch, strings.Replace(exclude, "!seen", "seen", 1) + join, false},
		{"boundedKeys", batch, "if (keys.length > 5) return; " + exclude + join, false},
		{"fixedBatch", "keys: [string, string], records: Row[], seen: Set<string>", exclude + join, false},
		{"aliasedRecords", batch, "const other = records; other.splice(1); " + exclude + join, false},
		{"editedSnapshot", batch, exclude + "missing.length = 1; " + join, false},
		{"truncated", batch, exclude + strings.Replace(join, "console.log(match.id)", "break", 1), false},
		{"editMatch", batch, exclude + strings.Replace(join, "console.log(match.id)", "match.id = ''", 1), false},
	}
	files := make(map[string]string)
	for _, sample := range cases {
		files[sample.name+".ts"] = "type Row = { id: string; active: boolean }; declare const first: Row; " +
			"export function keep(" + sample.parameters + ") { " + sample.body + " }"
	}
	project := testprogram.New(t, files)
	for _, proofOnly := range []bool{false, true} {
		for _, sample := range cases {
			file := project.File(t, sample.name+".ts")
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
			context.Scan.ProofOnlyRules = map[string]bool{findRuleID: proofOnly}
			confirmed := false
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				if report.RuleID == findRuleID && report.Details != nil && report.Details.String("confidenceReason") == evidence.RepeatedSearch {
					if _, fixable := report.Details.Get("findLookup"); fixable && strings.HasPrefix(sample.name, "reverse") {
						t.Errorf("%s should remain manual", sample.name)
					}
					confirmed = true
				}
			}
			tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
				if ast.IsCallExpression(node) {
					checkCollectionCall(context, node)
				}
			})
			if confirmed != sample.confirmed {
				t.Errorf("%s proofOnly=%t: confirmed=%t, want %t", sample.name, proofOnly, confirmed, sample.confirmed)
			}
		}
	}
}

func TestRepeatedSearchInRecordLoops(t *testing.T) {
	const source = `
	type Row = { id: string; name: string };
	declare const first: Row;
	function join(items: Row[], records: Row[]) {
		for (const item of items) {
			const name = records.find(row => row.id === item.id)?.name;
			const match = records.find(row => item.name === row.name);
			if (!match) continue;
			consume(name, match);
		}
	}
	function guarded(items: Row[], records: Row[]) {
		for (const item of items) {
			if (!item.id) continue;
			const match = records.find(row => row.id === item.id);
		}
	}
	function shortCircuit(items: Row[], records: Row[]) {
		for (const item of items) {
			const match = records.find(row => row.id === item.id);
			if (match) break;
		}
	}
	function bounded(items: Row[], records: Row[] = [first]) {
		for (const item of items) { const match = records.find(row => row.id === item.id); }
	}
	function narrowed(items: Row[], records: Row[]) {
		items = items.slice(0, 2);
		for (const item of items) { const match = records.find(row => row.id === item.id); }
	}
	function changed(items: Row[], records: Row[]) {
		for (const item of items) {
			const match = records.find(row => row.id === item.id);
			records.pop();
		}
	}
	function truncatedInput(items: Row[], records: Row[]) {
		const alias = items;
		for (const item of items) {
			const match = records.find(row => row.id === item.id);
			alias.length = 0;
		}
	}
	function truncatedLookup(items: Row[], records: Row[]) {
		const alias = records;
		alias.splice(1);
		for (const item of items) { const match = records.find(row => row.id === item.id); }
	}`
	project := testprogram.New(t, map[string]string{"probe.ts": source})
	file := project.File(t, "probe.ts")
	for _, proofOnly := range []bool{false, true} {
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
		context.Scan.ProofOnlyRules = map[string]bool{findRuleID: proofOnly}
		var confirmed []int
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.RuleID == findRuleID && report.Details != nil && report.Details.String("confidenceReason") == evidence.RepeatedSearch {
				confirmed = append(confirmed, tsx.ECMALine(file, report.Node.Pos())+1)
			}
		}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				checkCollectionCall(context, node)
			}
		})
		if fmt.Sprint(confirmed) != "[6 7]" {
			t.Errorf("proofOnly=%t: expected only unconditional record lookups, got %v", proofOnly, confirmed)
		}
	}
}

func TestRepeatedSearchOfQueriedRecords(t *testing.T) {
	const source = `
	type Row = { id: string }
	declare const service: {
		find(options: object): Promise<Row[]>;
		listOrders(options?: object): Promise<Row[]>;
		load(): Promise<Row[]>;
	}
	export async function queried(ids: string[]) {
		const rows = await service.find({ where: ids });
		return ids.map(id => rows.find(row => row.id === id));
	}
	export async function listed(ids: string[]) {
		const rows = await service.listOrders();
		for (const id of ids) { consume(rows.find(row => row.id === id)); }
	}
	export async function capped(ids: string[]) {
		const rows = await service.find({ take: 10 });
		return ids.map(id => id && rows.find(row => row.id === id));
	}
	export async function otherRead(ids: string[]) {
		const rows = await service.load();
		return ids.map(id => id && rows.find(row => row.id === id));
	}
	export async function once(id: string) {
		const rows = await service.find({});
		return rows.find(row => row.id === id);
	}`
	checkQueriedLookups(t, source, "[10 14]")
}

func TestRepeatedSearchOfKnexTable(t *testing.T) {
	const prelude = `import type { Knex as Database } from "knex";
	type Knex = { select(field: string): { from(table: string): Promise<Row[]> } };
	type Row = { id: string };
	declare const extras: Row[], replacement: Database;
	`
	const read = `const all: Row[] = await db.select("*").from("items");`
	const spread = `const rows: Row[] = [...all, ...extras];`
	const loop = `for (const [id, value] of Object.entries(input)) { const match = rows.find(row => row.id === id); }`
	for _, sample := range []struct {
		name, setup string
		confirmed   bool
	}{
		{"direct", strings.Replace(read, "all:", "rows:", 1), true},
		{"merged", read + spread, true},
		{"limited", strings.Replace(read, ";", ".limit(2);", 1) + spread, false},
		{"filtered", strings.Replace(read, ".from", ".where({ id: 1 }).from", 1) + spread, false},
		{"aggregate", strings.Replace(read, "*", "count(*)", 1) + spread, false},
		{"custom", read + spread, false},
		{"reassigned", "db = replacement;" + read + spread, false},
		{"mutated input", read + "all.length = 1;" + spread, false},
		{"sliced", read + "const rows = [...all.slice(0, 2), ...extras];", false},
		{"mutated output", read + spread + "rows.splice(1);", false},
		{"alias", read + spread + "const alias = rows; alias.pop();", false},
		{"source nullish alias", read + "const alias = all ?? []; alias.length = 1;" + spread, false},
		{"merged nullish alias", read + spread + "const alias = rows ?? []; alias.length = 1;", false},
		{"direct nullish alias", strings.Replace(read, "all:", "rows:", 1) + "const alias = rows ?? []; alias.length = 1;", false},
		{"short loop", read + spread, false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			client, iteration, expected := "Database", loop, "[]"
			if sample.name == "custom" {
				client = "Knex"
			}
			if sample.name == "short loop" {
				iteration = strings.Replace(loop, "Object.entries(input)", "[['one','value']]", 1)
			}
			if sample.confirmed {
				expected = "[6]"
			}
			checkQueriedLookups(t, prelude+"async function join(db: "+client+", input: Record<string, string>) {"+sample.setup+"\n"+iteration+"}", expected)
		})
	}
}

const invoiceClient = `
			export interface InvoiceDelegate { findMany(page: {take?: number}): Promise<{customerId: string}[]> }
			export interface CustomerDelegate { findMany(): Promise<{id: string}[]> }
			export class PrismaClient { invoice: InvoiceDelegate; customer: CustomerDelegate }`

func TestDictionaryPaginationInRepeatedLookup(t *testing.T) {
	for _, sample := range []struct {
		name, setup, options, calls, expected string
	}{
		{"small override", "", "{take: 5, ...options}", "load({take: 1})", "[]"},
		{"unrelated field", "", "{take: 5, ...options}", "load({skip: 1})", "[]"},
		{"no caller", "", "{take: 5, ...options}", "", "[]"},
		{"large override", "", "{take: 5, ...options}", "load({take: 500})", "[7]"},
		{"mixed callers", "", "{take: 5, ...options}", "load({skip: 1}); load({take: 500})", "[7]"},
		{"final limit", "", "{...options, take: 5}", "load({take: 500})", "[]"},
		{"mutated alias", "const page = options; page.take = 1;", "{take: 5, ...page}", "load({take: 500})", "[]"},
		{"guarded", "if (options.take > 5) return;", "{take: 5, ...options}", "load({take: 500})", "[]"},
		{"unknown last spread", "", "{take: 5, ...options}", "const later = {take: 1}; load({take: 500, ...later})", "[]"},
	} {
		t.Run(sample.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"node_modules/@prisma/client/index.d.ts": invoiceClient,
				"probe.ts": `import { PrismaClient } from "@prisma/client";
					const db = new PrismaClient();
					export async function load(options: Record<string, number>) {
						` + sample.setup + `
						const invoices = await db.invoice.findMany(` + sample.options + `);
						const customers = await db.customer.findMany();
						return invoices.filter(row => row.customerId).map(invoice => customers.find(customer => customer.id === invoice.customerId));
					}
					` + sample.calls,
			})
			checkQueriedProject(t, project, sample.expected)
		})
	}
}

func TestDictionaryCallerArguments(t *testing.T) {
	const optional = "options?: Record<string, number>"
	const nullable = "options: Record<string, number> | null"
	const largeDefault = "options: Record<string, number> = {take: 500}"
	const withThis = "this: void, options: Record<string, number>, metadata?: object"
	for _, sample := range []struct{ name, parameters, calls, expected string }{
		{"erased receiver", withThis, "load({take: 500}, {take: 1})", "[6]"},
		{"metadata is unrelated", withThis, "load({take: 1}, {take: 500})", "[]"},
		{"omitted default", largeDefault, "load()", "[6]"},
		{"undefined default", largeDefault, "load(undefined)", "[6]"},
		{"overridden default", largeDefault, "load({take: 1})", "[]"},
		{"no call", largeDefault, "", "[]"},
		{"shadowed undefined", largeDefault, "function preview(undefined: Record<string, number>) { load(undefined); }", "[]"},
		{"spread may supply small page", largeDefault, "const args = [{take: 1}] as const; load(...args)", "[]"},
		{"optional large", optional, "load({take: 500})", "[6]"},
		{"optional small", optional, "load({take: 1}); load()", "[]"},
		{"nullable large", nullable, "load({take: 500})", "[6]"},
		{"null does not override", nullable, "load(null)", "[]"},
		{"ambiguous dictionary", "options: Record<string, number> | {skip: number}", "load({skip: 1})", "[]"},
	} {
		t.Run(sample.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"node_modules/@prisma/client/index.d.ts": invoiceClient,
				"probe.ts": `import { PrismaClient } from "@prisma/client";
					const db = new PrismaClient();
					export async function load(` + sample.parameters + `) {
						const invoices = await db.invoice.findMany({take: 5, ...options});
						const customers = await db.customer.findMany();
						return invoices.filter(row => row.customerId).map(invoice => customers.find(customer => customer.id === invoice.customerId));
					}
					` + sample.calls,
			}, func(options *core.CompilerOptions) {
				options.StrictNullChecks = core.TSTrue
			})
			checkQueriedProject(t, project, sample.expected)
		})
	}
}

func TestLoggedPageSizePreservesLookupBound(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/@prisma/client/index.d.ts": invoiceClient,
		"probe.ts": `import { PrismaClient } from "@prisma/client";
			const db = new PrismaClient();
			declare function log(value: number | undefined): void;
			export async function preview() {
				const page = {take: 1};
				log(page.take);
				const invoices = await db.invoice.findMany(page);
				const customers = await db.customer.findMany();
				return invoices.map(invoice => customers.find(customer => customer.id === invoice.customerId));
			}
			export async function download() {
				const page: {take?: number} = {take: 1};
				log(page.take);
				delete page.take;
				const invoices = await db.invoice.findMany(page);
				const customers = await db.customer.findMany();
				return invoices.map(invoice => customers.find(customer => customer.id === invoice.customerId));
			}`,
	})
	checkQueriedProject(t, project, "[17]")
}

func checkQueriedLookups(t *testing.T, source, expected string) {
	t.Helper()
	project := testprogram.New(t, map[string]string{"probe.ts": source})
	checkQueriedProject(t, project, expected)
}

func checkQueriedProject(t *testing.T, project *testprogram.Project, expected string) {
	t.Helper()
	file := project.File(t, "probe.ts")
	for _, proofOnly := range []bool{false, true} {
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
		context.Scan.ProofOnlyRules = map[string]bool{findRuleID: proofOnly}
		var confirmed []int
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.Details != nil && report.Details.String("confidenceReason") == evidence.RepeatedSearch {
				confirmed = append(confirmed, tsx.ECMALine(file, report.Node.Pos())+1)
			}
		}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				checkCollectionCall(context, node)
			}
		})
		if fmt.Sprint(confirmed) != expected {
			t.Errorf("proofOnly=%t: expected %s queried lookups, got %v", proofOnly, expected, confirmed)
		}
	}
}

func TestCappedQueryIsNotConfirmed(t *testing.T) {
	const prelude = `
	type Row = { id: string; email: string };
	type Options = { where?: object; take?: number };
	enum Kind { A = "a", B = "b" }
	declare const repo: { find(...options: unknown[]): Promise<Row[]> };
	declare function build(): Options;
	declare function filter(): { where: object };
	`
	for _, sample := range []struct {
		name, parameters, setup, read, input string
		confirmed                            bool
	}{
		{name: "literal filter", read: "{ where: { email: ids[0] } }", confirmed: true},
		{name: "many keys", read: "{ where: { id: ids } }", confirmed: true},
		{name: "key operator", read: "{ id: { $in: ids } }", confirmed: true},
		{name: "relation key", read: "{ where: { owner: { id: ids[0] } } }", confirmed: true},
		{name: "uncapped const", setup: "const options = { where: {} };", read: "options", confirmed: true},
		{name: "uncapped result", read: "filter()", confirmed: true},
		{name: "const", setup: "const options = { take: 10 };", read: "options"},
		{name: "spread const", setup: "const page = { limit: 10 };", read: "{ ...page, where: {} }"},
		{name: "spread parameter", parameters: "page: Options,", read: "{ ...page }"},
		{name: "nested const", setup: "const page = { take: 10 };", read: "{}, { options: page }"},
		{name: "parameter", parameters: "options: Options,", read: "options"},
		{name: "result", read: "build()"},
		{name: "pageSize", read: "{ pageSize: 10 }"},
		{name: "perPage", read: "{ perPage: 10 }"},
		{name: "per_page", read: "{ per_page: 10 }"},
		{name: "maxResults", read: "{ maxResults: 10 }"},
		{name: "count", read: "{ count: 10 }"},
		{name: "size", read: "{ size: 10 }"},
		{name: "$limit", read: "{ $limit: 10 }"},
		{name: "quoted", read: `{ "take": 10 }`},
		{name: "shorthand", setup: "const take = 10;", read: "{ take }"},
		{name: "one key", read: "{ where: { id: ids[0] } }"},
		{name: "one key filter", read: "{ _id: ids[0] }"},
		{name: "one key shorthand", setup: "const id = ids[0];", read: "{ where: { id } }"},
		{name: "const list", setup: `const wanted = ["a", "b"];`, read: "{}", input: "wanted"},
		{name: "enum values", read: "{}", input: "Object.values(Kind)"},
	} {
		input := sample.input
		if input == "" {
			input = "ids"
		}
		source := prelude + "export async function join(" + sample.parameters + " ids: string[]) { " + sample.setup +
			" const rows = await repo.find(" + sample.read + "); for (const id of " + input + ") { consume(rows.find(row => row.id === id)); } }"
		project := testprogram.New(t, map[string]string{"probe.ts": source})
		file := project.File(t, "probe.ts")
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
		confirmed := false
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			confirmed = report.ContextualReason == "" && report.Details != nil && report.Details.String("confidenceReason") == evidence.RepeatedSearch
		}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				checkCollectionCall(context, node)
			}
		})
		if confirmed != sample.confirmed {
			t.Errorf("%s: confirmed=%t, want %t", sample.name, confirmed, sample.confirmed)
		}
	}
}

func TestShortStartingListIsNotConfirmed(t *testing.T) {
	const source = `
	type Row = { id: string; items(): string[] };
	declare const first: Row, second: Row;
	export class Fixed {
		private readonly sections: Row[] = [first, second];
		all() { return this.sections.reduce<string[]>((all, section) => [...all, ...section.items()], []); }
	}
	export class Grown {
		private sections: Row[] = [first];
		add(row: Row) { this.sections.push(row); }
		all() { return this.sections.reduce<string[]>((all, section) => [...all, ...section.items()], []); }
	}
	export function defaulted(sections: Row[] = [first, second]) {
		return sections.reduce<Row[]>((all, section) => [...all, section], []);
	}
	export function lookup(rows: Row[], records: Row[] = [first]) {
		return rows.map(item => ({ found: records.find(row => row.id === item.id) }));
	}`
	project := testprogram.New(t, map[string]string{"probe.ts": source})
	file := project.File(t, "probe.ts")
	for _, proofOnly := range []bool{false, true} {
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
		context.Scan.ProofOnlyRules = map[string]bool{findRuleID: proofOnly, reduceRuleID: proofOnly}
		var confirmed []int
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.Details != nil && report.Details.String("confidence") == "confirmed" {
				confirmed = append(confirmed, tsx.ECMALine(file, report.Node.Pos())+1)
			}
		}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				checkCollectionCall(context, node)
			}
		})
		if fmt.Sprint(confirmed) != "[11]" {
			t.Errorf("proofOnly=%t: expected only the grown field, got %v", proofOnly, confirmed)
		}
	}
}

func TestCollectionProofOnlyMatchesFullPass(t *testing.T) {
	const source = `
	type Row = { id: string; parts: string[] };
	export const lookup = (rows: Row[], records: Row[]) =>
		rows.map(item => { return records.find(row => row.id === item.id)!.id; });
	export function flatten(rows: Row[]) {
		return rows.reduce<string[]>((acc, row) => [...acc, ...row.parts], []);
	}
	export function enumerate(rows: Record<string, string>[]) {
		return rows.reduce<string[]>((acc, row) => acc.concat(Object.values(row)), []);
	}
	export function guarded(rows: Row[], records: Row[]) {
		return rows.map(item => item.id && records.find(row => row.id === item.id));
	}
	export function unrelated(rows: Row[], other: string[]) {
		return rows.reduce<string[]>((acc, row) => [...acc, ...other], []);
	}
	export function columns(rows: Row[]) {
		return rows.reduce<string[]>((acc, row) => { const names = Object.keys(row); return acc.concat(names); }, []);
	}
	export function nested(rows: Row[]) {
		return rows.reduce<string[]>((acc, row) => { const names = Object.keys(row.parts); return [...acc, ...names]; }, []);
	}
	export function emptied(rows: Row[]) {
		return rows.reduce<string[]>((acc, row) => { const names = Object.keys(row); names.length = 0; return acc.concat(names); }, []);
	}
	export function constant(rows: Row[], other: Row) {
		return rows.reduce<string[]>((acc, row) => { const names = Object.keys(other); return acc.concat(names); }, []);
	}`
	project := testprogram.New(t, map[string]string{"probe.ts": source})
	file := project.File(t, "probe.ts")
	for _, proofOnly := range []bool{false, true} {
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
		context.Scan.ProofOnlyRules = map[string]bool{findRuleID: proofOnly, reduceRuleID: proofOnly}
		var confirmed []int
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.Details != nil {
				switch report.Details.String("confidenceReason") {
				case evidence.RepeatedSearch, evidence.CopiedPrefix:
					confirmed = append(confirmed, tsx.ECMALine(file, report.Node.Pos())+1)
					return
				}
			}
			if proofOnly {
				t.Errorf("proof-only path emitted %s without proof", report.RuleID)
			}
		}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				checkCollectionCall(context, node)
			}
		})
		if fmt.Sprint(confirmed) != "[4 6 9 18 21]" {
			t.Errorf("proofOnly=%t: expected projection and four copies, got %v", proofOnly, confirmed)
		}
	}
}

func TestFindReturnExpressionDoesNotRepeat(t *testing.T) {
	const source = `
	function check(keys: string[], rows: {id: string}[]) {
		for (const key of keys) if (key) return rows.find(row => row.id === key);
		for (const key of keys) { return rows.findIndex(row => row.id === key); }
		for (const key of keys) { if (rows.find(row => row.id === key)) return key; }
		for (const key of keys) { (() => { return rows.find(row => row.id === key); })(); }
		for (const key of keys) { try { return rows.find(row => row.id === key); } finally { continue; } }
		return keys.map(key => { return rows.find(row => row.id === key); });
	}`
	project := testprogram.New(t, map[string]string{"probe.ts": source})
	file := project.File(t, "probe.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	var reported []int
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		reported = append(reported, tsx.ECMALine(file, report.Node.Pos())+1)
	}
	tsx.ForEachDescendant(file.AsNode(), func(call *ast.Node) {
		if ast.IsCallExpression(call) && ast.IsPropertyAccessExpression(call.Expression()) {
			CheckFind(call, context)
		}
	})
	if fmt.Sprint(reported) != "[5 6 7 8]" {
		t.Fatalf("expected only repeatable lookups on lines 5–8, got %v", reported)
	}
}

func TestFindControlFlowContext(t *testing.T) {
	const lookup = "keys.filter(key => !rows.find(row => row.id === key))"
	const loop = "for (const key of keys) { if (rows.find(row => row.id === key)) "
	for _, sample := range []struct {
		body       string
		contextual bool
	}{
		{"if (mismatch) { const missing = " + lookup + "; throw new Error(missing.join(',')); }", true},
		{"if (mismatch) { throw new Error(" + lookup + ".join(',')); }", true},
		{"if (mismatch) { const missing = " + lookup + "; return missing; }", false},
		{"if (mismatch) { const missing = " + lookup + "; throw new Error('missing'); }", false},
		{"if (mismatch) { const missing = " + lookup + "; publish(missing); throw new Error(missing); }", false},
		{"const missing = " + lookup + "; if (missing.length) throw new Error(missing);", false},
		{loop + "{ return key; } }", true},
		{loop + "return key; }", true},
		{loop + "consume(key); }", false},
		{loop + "return other; }", false},
		{loop + "{ const key = other; return key; } }", false},
	} {
		source := "function check(keys: string[], rows: {id: string}[], mismatch: boolean) { " + sample.body + " }"
		project := testprogram.New(t, map[string]string{"probe.ts": source})
		file := project.File(t, "probe.ts")
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
		var reports []string
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			reports = append(reports, report.ContextualReason)
		}
		tsx.ForEachDescendant(file.AsNode(), func(call *ast.Node) {
			if ast.IsCallExpression(call) && ast.IsPropertyAccessExpression(call.Expression()) && call.Expression().Name().Text() == "find" {
				CheckFind(call, context)
			}
		})
		if len(reports) != 1 || (reports[0] != "") != sample.contextual {
			t.Errorf("%s: got %q, want one finding with contextual=%t", sample.body, reports, sample.contextual)
		}
	}
}

func TestFindProbesShareOnlyAnArrayAndPath(t *testing.T) {
	const source = `
	declare const rows: {id: string, code: number}[];
	declare const probe: string | null;
	declare const other: number;
	rows.find(row => row.id === "a");
	rows.find(row => row.id === "a");
	rows.find(item => probe === item.id);
	rows.find(row => row.id === "a");
	rows.find(item => item.code === other);
	function lookup(rows: {id: number}[]) {
		return rows.find(row => row.id === other);
	}
	type Tagged = {kind: "row"} | {kind: "header"};
	declare const entries: Tagged[];
	entries.find((entry): boolean => entry.kind === "row");
	entries.find((entry): boolean => entry.kind === "header");
	entries.find((entry): entry is {kind: "header"} => entry.kind === "header");
	`
	project := testprogram.New(t, map[string]string{"probe.ts": source})
	file := project.File(t, "probe.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	var got []string
	tsx.ForEachDescendant(file.AsNode(), func(call *ast.Node) {
		if !ast.IsCallExpression(call) {
			return
		}
		facts := findLookupFacts(call, findKeySides(call), context)
		if facts == nil {
			got = append(got, "narrowed")
			return
		}
		got = append(got, fmt.Sprintf("%s (%t)", facts.KeyType, facts.InferKey))
	})
	const want = "string | null (false), string | null (false), string | null (false), string | null (false), number (true), number (true), narrowed, narrowed, narrowed"
	if actual := strings.Join(got, ", "); actual != want {
		t.Errorf("got %s, want %s", actual, want)
	}
}

func TestFindMixedProbeCoverageAfterDuplicates(t *testing.T) {
	const source = `
	declare const rows: {id: string}[];
	declare const nullable: string | null;
	declare const optional: string | undefined;
	declare const either: string | null | undefined;
	rows.find(row => row.id === nullable);
	rows.find(row => row.id === "first");
	rows.find(row => row.id === nullable);
	rows.find(row => row.id === optional);
	`
	for _, sample := range []struct{ suffix, want string }{
		{"", "unknown"},
		{"rows.find(row => row.id === either);", "string | null | undefined"},
	} {
		project := testprogram.New(t, map[string]string{"mixed.ts": source + sample.suffix})
		file := project.File(t, "mixed.ts")
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
		first := testprogram.Find(file, ast.IsCallExpression)
		facts := findLookupFacts(first, findKeySides(first), context)
		if facts == nil || facts.InferKey || facts.KeyType != sample.want {
			t.Errorf("first lookup got %+v, want explicit key %q", facts, sample.want)
		}
	}
}

func TestFindOptionalProbeAcrossCompilerSettings(t *testing.T) {
	const source = `
	declare const rows: {id: string}[];
	declare const input: {required: string, optional?: string};
	rows.find(row => row.id === input.required);
	`
	for _, sample := range []struct {
		name, suffix string
		strict       core.Tristate
		infer        bool
	}{
		{"required", "", core.TSFalse, true},
		{"optional after identical loose type", "rows.find(row => row.id === input.optional);", core.TSFalse, false},
		{"optional under strict", "rows.find(row => row.id === input.optional);", core.TSTrue, false},
		{"optional chain", "rows.find(row => row.id === input?.required);", core.TSFalse, false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{"lookup.ts": source + sample.suffix}, func(options *core.CompilerOptions) {
				options.StrictNullChecks = sample.strict
			})
			file := project.File(t, "lookup.ts")
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
			want := "string | undefined"
			if sample.infer {
				want = "string"
			}
			tsx.ForEachDescendant(file.AsNode(), func(call *ast.Node) {
				if ast.IsCallExpression(call) {
					facts := findLookupFacts(call, findKeySides(call), context)
					if facts == nil || facts.InferKey != sample.infer || facts.KeyType != want {
						t.Errorf("got %+v, want key %q, infer %t", facts, want, sample.infer)
					}
				}
			})
		})
	}
}

func TestOptionalLookupKeyUnions(t *testing.T) {
	const source = `
	type MaybeId = number | null | undefined;
	declare const existing: number | null | undefined;
	declare const aliased: MaybeId;
	declare const nullable: number | null;
	declare const literal: "undefined";
	declare const acceptsVoid: number | void;
	`
	project := testprogram.New(t, map[string]string{"keys.ts": source})
	file := project.File(t, "keys.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	for _, sample := range []struct {
		name  string
		widen bool
	}{
		{"existing", false},
		{"aliased", false},
		{"nullable", true},
		{"literal", true},
		{"acceptsVoid", false},
	} {
		declaration := testprogram.Find(file, func(node *ast.Node) bool {
			return ast.IsVariableDeclaration(node) && node.Name().Text() == sample.name
		})
		covering := context.Checker.GetTypeAtLocation(declaration.Name())
		want := context.Checker.TypeToString(covering)
		if got := lookupKeyText(context.Checker, covering, false); got != want {
			t.Errorf("required %s: got %q, want %q", sample.name, got, want)
		}
		if sample.widen {
			want += " | undefined"
		}
		if got := lookupKeyText(context.Checker, covering, true); got != want {
			t.Errorf("optional %s: got %q, want %q", sample.name, got, want)
		}
	}
}

func BenchmarkFindLookupFacts(b *testing.B) {
	for _, count := range []int{1, 16, 128} {
		b.Run(fmt.Sprintf("arrays=%d", count), func(b *testing.B) {
			var source strings.Builder
			for i := range count {
				fmt.Fprintf(&source, "function lookup%d(rows: {id: string}[], ids: string[]) { return ids.map(id => rows.find(row => row.id === id)); }\n", i)
			}
			project := testprogram.New(b, map[string]string{"lookups.ts": source.String()})
			file := project.File(b, "lookups.ts")
			var calls []*ast.Node
			tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
				if ast.IsCallExpression(node) && findKeySides(node) != nil {
					calls = append(calls, node)
				}
			})
			if len(calls) != count {
				b.Fatalf("got %d calls, want %d", len(calls), count)
			}
			b.ReportAllocs()
			for b.Loop() {
				context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
				for _, call := range calls {
					facts := findLookupFacts(call, findKeySides(call), context)
					if facts == nil || !facts.InferKey || facts.KeyType != "string" {
						b.Fatal("missing lookup key")
					}
				}
			}
		})
	}
}
