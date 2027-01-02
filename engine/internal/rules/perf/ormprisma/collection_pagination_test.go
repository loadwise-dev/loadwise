package ormprisma

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collectionanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestPaginationAfterOptionWrites(t *testing.T) {
	for _, sample := range []struct {
		name, setup, options string
		want                 collectionanalysis.CollectionSize
	}{
		{"constant", "const page = {take: 5};", "page", "bounded"},
		{"constant alias", "const page = {take: 5}; const alias = page;", "alias", "bounded"},
		{"open", "const page = {where: {}};", "page", "large"},
		{"filter read", "const page = {where: {}}; const filter = page.where;", "page", "large"},
		{"limit read", "const page = {take: 5}; const size = page.take;", "page", "bounded"},
		{"logged limit", "const page = {take: 5}; log(page.take);", "page", "bounded"},
		{"logged limit with spreads", "const page = {take: 5}; log(page.take);", "{...page, ...page}", "bounded"},
		{"method can mutate receiver", "const page = {take: 5, grow: function(){this.take = 500}}; page.grow();", "page", "unknown"},
		{"getter can mutate receiver", "const page = {take: 5, get size(){this.take = 500; return this.take}}; log(page.size);", "page", "unknown"},
		{"logged then overwritten", "const page = {take: 5}; log(page.take); page.take = 500;", "page", "unknown"},
		{"dictionary override", "", "{take: 5, ...overrides}", "unknown"},
		{"dictionary default", "", "{...overrides, take: 5}", "bounded"},
		{"closed filter", "", "{take: 5, ...filterOptions}", "bounded"},
		{"read then write", "const page = {take: 5}; const size = page.take; page.take = 500;", "page", "unknown"},
		{"getter escapes", "const page = {take: 5, get self(){return this}}; const alias = page.self; alias.take = 500;", "page", "unknown"},
		{"reused spreads", "const page = {take: 5}; const copy = {...page};", "{...page, ...page}", "bounded"},
		{"spread invokes getter", "const page = {get where(){this.take = 500; return {}}, take: 5}; const copy = {...page};", "page", "unknown"},
		{"spread getter before size", "const page = {get where(){this.take = 500; return {}}, take: 5};", "{...page}", "unknown"},
		{"final size after getter", "const page = {get where(){this.take = 500; return {}}, take: 5};", "{...page, take: 2}", "bounded"},
		{"mutation across spreads", "const page = {take: 5}; const copy = {...page}; page.take = 500;", "{...page, ...page}", "unknown"},
		{"increased", "const page = {take: 5}; page.take = 500;", "page", "unknown"},
		{"added", "const page: {take?: number} = {}; page.take = 5;", "page", "unknown"},
		{"deleted", "const page: {take?: number} = {take: 5}; delete page.take;", "page", "unknown"},
		{"conditional", "const page = {take: 5}; if (flag) page.take = 500;", "page", "unknown"},
		{"partial", "const page = flag ? {take: 5} : {};", "page", "unknown"},
		{"escaped", "const page = {take: 5}; mutate(page);", "page", "unknown"},
		{"aliased", "const page = {take: 5}; const alias = page ?? {}; alias.take = 500;", "page", "unknown"},
		{"deferred", "const page = {take: 5}; function grow(){page.take = 500} grow();", "page", "unknown"},
		{"spread", "const page = {take: 5}; page.take = 500;", "{take: 2, ...page}", "unknown"},
		{"final override", "const page = {take: 5}; mutate(page);", "{...page, take: 2}", "bounded"},
		{"shadow", "const page = {take: 5}; {const page = {}; mutate(page);}", "page", "bounded"},
	} {
		t.Run(sample.name, func(t *testing.T) {
			source := sample.setup + "return await db.user.findMany(" + sample.options + ");"
			got := tracedQueryResult(t, source)
			if got.Size != sample.want {
				t.Errorf("got %+v, want %s", got, sample.want)
			}
		})
	}
}

func TestOptionUsesRetainCallIdentity(t *testing.T) {
	const source = `const page = {take: 5};
		function options() { return [page, {...page}]; }`
	project := testprogram.New(t, map[string]string{"options.ts": source})
	file := project.File(t, "options.ts")
	items := testprogram.Find(file, ast.IsReturnStatement).Expression().Elements()
	// A direct use can be the query itself. When tracing a spread, the
	// separate direct use is an escape, even after the summary is cached.
	for _, index := range []int{0, 1, 0} {
		got := effectiveLimit(items[index], []string{"take"}, project.Checker, 0)
		if got == nil || (got.Count != nil) != (index == 0) {
			t.Errorf("options[%d]: got %+v", index, got)
		}
	}
}

func TestRepeatedSpreadsRespectFieldAndAliasDepth(t *testing.T) {
	const source = `function options() {
		const size = 5;
		const inner = {take: size, limit: 8};
		const page = inner;
		return [{...page}, {...page, take: 2}, {...{...page}}, {...page}];
	}`
	project := testprogram.New(t, map[string]string{"options.ts": source})
	items := testprogram.Find(project.File(t, "options.ts"), ast.IsReturnStatement).Expression().Elements()
	for _, sample := range []struct {
		index int
		names []string
		want  float64
	}{
		{0, []string{"take"}, 5},
		{1, []string{"take"}, 2},
		{3, []string{"take"}, 5},
		{3, []string{"take", "limit"}, 8},
		{0, []string{"limit"}, 8},
		{3, []string{"take"}, 5},
	} {
		got := effectiveLimit(items[sample.index], sample.names, project.Checker, 0)
		if got == nil || got.Count == nil || *got.Count != sample.want {
			t.Fatalf("options[%d] %v: got %+v, want %v", sample.index, sample.names, got, sample.want)
		}
	}
	// The extra spread exhausts the alias budget before reaching inner.
	if got := effectiveLimit(items[2], []string{"take"}, project.Checker, 0); got == nil || got.Size != "unknown" {
		t.Fatalf("deep spread reused a shallow result: %+v", got)
	}
	if got := effectiveLimit(items[0], []string{"take"}, project.Checker, 0); got == nil || got.Count == nil || *got.Count != 5 {
		t.Fatalf("shallow spread reused an exhausted result: %+v", got)
	}
	if got := effectiveLimit(items[3], []string{"top"}, project.Checker, 0); got != nil {
		t.Fatalf("missing field reused another limit: %+v", got)
	}
}

func TestCollectionAliasBounds(t *testing.T) {
	for _, sample := range []struct {
		name, setup string
		want        collectionanalysis.CollectionSize
	}{
		{"nullish", "const target = ids ?? []; target.push(...incoming);", "unknown"},
		{"fallback", "const target = ids || []; target.push(...incoming);", "unknown"},
		{"conditional", "const target = flag ? ids : []; target.push(...incoming);", "unknown"},
		{"guarded", "const target = flag && ids; if (target) target.push(...incoming);", "unknown"},
		{"assertion", "const target = (ids as number[]); target.push(...incoming);", "unknown"},
		{"direct mutation", "(ids ?? []).push(...incoming);", "unknown"},
		{"direct length write", "ids.length = 500;", "unknown"},
		{"direct sparse write", "ids[500] = 7;", "unknown"},
		{"cast sparse write", "(ids as any)[500] = 7;", "unknown"},
		{"captured length write", "const grow = () => { ids.length = incoming.length; }; grow();", "unknown"},
		{"shadowed length write", "{ const ids = [2]; ids.length = 500; }", "bounded"},
		{"direct reads", "const first = ids[0]; const count = ids.length;", "bounded"},
		{"read", "const size = (ids ?? []).length;", "bounded"},
		{"copy", "const target = (ids ?? []).slice(); target.push(...incoming);", "bounded"},
		{"condition", "const target = ids ? [1] : [2]; target.push(...incoming);", "bounded"},
		{"left guard", "const target = ids && [1]; target.push(...incoming);", "bounded"},
		{"iterated choice", "const selected = flag ? ids : await Promise.all(ids.map(id => id)); for (const id of selected) {}", "bounded"},
		{"escaped choice", "const selected = flag ? ids : await Promise.all(ids.map(id => id)); mutate(selected); for (const id of selected) {}", "unknown"},
	} {
		t.Run(sample.name, func(t *testing.T) {
			got := tracedQueryResult(t, "const ids = Array.of(1); "+sample.setup+" return ids;")
			if got.Size != sample.want {
				t.Errorf("got %+v, want %s", got, sample.want)
			}
		})
	}
}

func TestWidenedLiteralWriteBounds(t *testing.T) {
	for _, sample := range []struct {
		name, setup string
		want        collectionanalysis.CollectionSize
	}{
		{"sparse", "const ids: any = [1]; ids[1e6] = 2;", "unknown"},
		{"length", "const ids = [1] as any; ids.length = 500;", "unknown"},
		{"in bounds", "const ids: any = [1]; ids[0] = 2;", "bounded"},
		{"string key", "const ids: any = [1]; ids['1e6'] = 2;", "bounded"},
		{"object key", "const ids: any = {}; ids[1e6] = 2;", "bounded"},
	} {
		t.Run(sample.name, func(t *testing.T) {
			got := tracedQueryResult(t, sample.setup+" return ids;")
			if got.Size != sample.want {
				t.Errorf("got %+v, want %s", got, sample.want)
			}
		})
	}
}

func TestKnownArrayWriteBounds(t *testing.T) {
	cases := []struct {
		name, statement string
		bounded         bool
	}{
		{"first", "ids[0] = 4", true},
		{"last", "ids['1'] = 4", true},
		{"reset", "ids.length = 0", true},
		{"conditionalReset", "if (flag) ids['length'] = 0", true},
		{"negative", "ids[-500] = 4", true},
		{"named", "ids['label'] = 4", true},
		{"leadingZero", "ids['0500'] = 4", true},
		{"nonIndex", "ids['4294967295'] = 4", true},
		{"lastIndex", "ids['4294967294'] = 4", false},
		{"far", "ids[500] = 4", false},
		{"dynamic", "ids[index] = 4", false},
		{"laterGrowth", "ids[0] = 4; ids.length = 500", false},
		{"compound", "ids.length += 500", false},
		{"resetAfterGrowth", "ids[500] = 4; if (flag) ids.length = 0", false},
	}
	files := make(map[string]string, len(cases))
	for _, sample := range cases {
		files[sample.name+".ts"] = "export function visit(flag: boolean, index: number) { const ids = Array.of(1, 2); " +
			sample.statement + "; for (const id of ids) console.log(id); }"
	}
	project := testprogram.New(t, files)
	for _, sample := range cases {
		file := project.File(t, sample.name+".ts")
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
		loop := testprogram.Find(file, ast.IsForOfStatement)
		domain := LoopDomainLoopDomain(loop.AsForInOrOfStatement().Statement.Expression(), context)
		if _, bounded := BoundedDomainReason(domain); bounded != sample.bounded {
			t.Errorf("%s: got %+v, want bounded=%t", sample.name, domain, sample.bounded)
		}
	}
}

func TestIterationOnlyAliasBounds(t *testing.T) {
	const choice = "const ids = [1, 2]; const selected = flag ? ids : ids.map(id => id);"
	for _, sample := range []struct {
		name, setup string
		want        collectionanalysis.CollectionSize
	}{
		{"single value", "const id = 'task'; const selected = Array.isArray(id) ? id : [id];", "bounded"},
		{"conditional rows", choice, "bounded"},
		{"fallback rows", "const ids = [1, 2]; const selected = ids ?? [];", "bounded"},
		{"source filled", choice + " ids.push(...incoming);", "unknown"},
		{"source length changed", choice + " ids.length = incoming.length;", "unknown"},
		{"fallback length changed", "const ids = [1, 2]; const selected = ids ?? []; ids['length'] = 500;", "unknown"},
		{"sparse dynamic index", "const ids = [1, 2]; const selected = ids ?? []; ids[incoming.length] = 7;", "unknown"},
		{"sparse constant index", choice + " ids[500] = 7;", "unknown"},
		{"grown before alias", "const ids = [1]; ids.length = 500; const selected = flag ? ids : [];", "unknown"},
		{"shadowed writes", choice + " { const ids = [3]; ids.length = 500; ids[400] = 7; }", "bounded"},
		{"length and index reads", choice + " const count = ids.length; const first = ids[0];", "bounded"},
		{"alias filled", choice + " selected.push(...incoming);", "unknown"},
		{"alias escaped", choice + " fill(selected);", "unknown"},
		{"captured alias", choice + " const grow = () => selected.push(...incoming); grow();", "unknown"},
		{"open alternative", "const ids = [1, 2]; const selected = flag ? ids : incoming;", "unknown"},
	} {
		t.Run(sample.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"main.ts": "declare const incoming: number[]; declare function fill(ids: number[]): void;" +
					"async function run(flag: boolean) {" + sample.setup + " for (const item of selected) {} }",
			})
			file := project.File(t, "main.ts")
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
			loop := testprogram.Find(file, ast.IsForOfStatement)
			got := CollectionProvenance(loop.AsForInOrOfStatement().Expression, context)
			if got.Size != sample.want {
				t.Errorf("got %+v, want %s", got, sample.want)
			}
		})
	}
}

func TestDerivedQueryWindows(t *testing.T) {
	for _, sample := range []struct {
		expression string
		want       collectionanalysis.CollectionSize
	}{
		{"rows.map(row => row.id).slice()", "large"},
		{"rows.map(row => row.id).slice(1)", "large"},
		{"rows.slice(0, 100).map(row => row.id)", "bounded"},
		{"rows.map(row => row.id).slice(0, 101)", "unknown"},
		{"rows.slice(-200).filter(row => row.id)", "unknown"},
		{"rows.slice(0, 7).slice(0, 200)", "bounded"},
		{"[1,2].slice(0, 200)", "bounded"},
	} {
		t.Run(sample.expression, func(t *testing.T) {
			got := tracedQueryResult(t, "const rows = await db.user.findMany(); return "+sample.expression+";")
			if got.Size != sample.want || sample.want == "large" && got.Source != collectionanalysis.CollectionSourceDatabase {
				t.Errorf("got %+v, want %s", got, sample.want)
			}
		})
	}
}

func tracedQueryResult(t *testing.T, body string) collectionanalysis.CollectionProvenance {
	t.Helper()
	project := testprogram.New(t, map[string]string{
		"node_modules/@prisma/client/index.d.ts": `
			export interface UserDelegate { findMany(args?: {where?: object; take?: number}): Promise<{id: string}[]> }
			export class PrismaClient { user: UserDelegate }
		`,
		"main.ts": `import { PrismaClient } from '@prisma/client';
			const db = new PrismaClient();
			declare function mutate(page: object): void;
			declare function log(value: number): void;
			declare const overrides: Record<string, number>;
			declare const filterOptions: {where: object};
			declare const incoming: number[];
			async function run(flag: boolean) {` + body + "}",
	})
	file := project.File(t, "main.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
	returned := testprogram.Find(file, func(node *ast.Node) bool {
		return ast.IsReturnStatement(node) && ast.IsBlock(node.Parent) && ast.IsFunctionDeclaration(node.Parent.Parent)
	})
	return CollectionProvenance(returned.Expression(), context)
}
