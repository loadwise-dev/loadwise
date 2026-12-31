package collectionscollection

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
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
	project := testprogram.New(t, map[string]string{"probe.ts": source})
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
		if fmt.Sprint(confirmed) != "[10 14]" {
			t.Errorf("proofOnly=%t: expected the two queried lookups, got %v", proofOnly, confirmed)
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
	rows.find(item => probe === item.id);
	rows.find(item => item.code === other);
	function lookup(rows: {id: number}[]) {
		return rows.find(row => row.id === other);
	}
	type Tagged = {kind: "row"} | {kind: "header"};
	declare const entries: Tagged[];
	entries.find((entry): boolean => entry.kind === "row");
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
	const want = "string | null (false), string | null (false), number (true), number (true), narrowed, narrowed"
	if actual := strings.Join(got, ", "); actual != want {
		t.Errorf("got %s, want %s", actual, want)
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
