package queryloopsguard

import (
	"reflect"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/functioncache"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormormloop"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

func TestForwardedLeafRebindsBeforeSkippingDeepQueries(t *testing.T) {
	const leaf = `export function load(key: number) { return key + OFFSET; }`
	const query = `import { PrismaClient } from '@prisma/client';
		const db = new PrismaClient();
		export async function load(key: number) {
			return db.user.findUnique({where: {id: key + OFFSET}});
		}`
	expand := func(text string) string { return strings.ReplaceAll(text, "OFFSET", strings.Repeat("1 + ", 80)+"1") }
	run := func(t *testing.T, index *functioncache.Index, helper, module, target string, queries int, skipped bool) reachedViaCall {
		t.Helper()
		project := testprogram.New(t, map[string]string{
			"node_modules/@prisma/client/index.d.ts": `export class PrismaClient {
				user: {findUnique(opts:object):Promise<object>};
				$queryRaw(strings:TemplateStringsArray,...args:unknown[]):Promise<object>;
			}`,
			"caller.ts": `import { fetchRow } from './service.js';
				export async function run(rows: {id:number}[]) { for (const row of rows) await fetchRow(row.id); }`,
			"service.ts": expand(`import { load } from '@app/rows';
				export function fetchRow(key:number) { return forward(key + OFFSET); }
				function forward(key:number) { return load(key + OFFSET); }`),
			"barrel.ts": "export { load } from './" + module + ".js';",
			"leaf.ts":   expand(helper), "storage.ts": expand(query),
		}, func(options *core.CompilerOptions) {
			options.PathsBasePath = testprogram.Root
			options.Paths = new(collections.OrderedMap[string, []string])
			options.Paths.Set("@app/rows", []string{target})
		})
		caller := project.File(t, "caller.ts")
		call := testprogram.Find(caller, ast.IsCallExpression)
		declaration := ormormloop.ProjectServiceFunction(call, project.Checker)
		if declaration == nil {
			t.Fatal("unresolved wrapper")
		}
		project.Engine.Scan.Functions = index
		context := &model.PerformanceRuleContext{Context: rule.NewContext(project.Engine.Scan, project.Engine, caller, "performance")}
		found := reachedOperations(call, declaration, context)
		if found.complete || !found.deep || len(found.operations) != queries || queries > 0 && found.operations[0].family != "prisma" {
			t.Fatalf("got %+v, want deep path with %d queries", found, queries)
		}
		if omitted := functionSummariesOf(project.Program).summaries[declaration] == nil; omitted != skipped {
			t.Fatalf("skipped deep traversal = %v, want %v", omitted, skipped)
		}
		return found
	}
	const barrel = "./barrel.ts"
	seed := functioncache.New(nil)
	disabled := run(t, nil, leaf, "leaf", barrel, 0, false)
	if first := run(t, seed, leaf, "leaf", barrel, 0, true); !reflect.DeepEqual(first, disabled) {
		t.Fatalf("disabled %+v, first pass %+v", disabled, first)
	}
	warm := functioncache.New(seed.Encode())
	run(t, warm, leaf, "leaf", barrel, 0, true)
	snapshot := warm.Encode()

	t.Run("paths redirect and restore", func(t *testing.T) {
		// Only compiler options change. Feed each generation the preceding snapshot.
		const storage = "./storage.ts"
		redirected := functioncache.New(snapshot)
		clean := run(t, nil, leaf, "leaf", storage, 1, false)
		if changed := run(t, redirected, leaf, "leaf", storage, 1, true); !reflect.DeepEqual(clean, changed) {
			t.Fatalf("clean %+v, redirected %+v", clean, changed)
		}
		if _, reused, _ := redirected.Stats(); reused < 2 {
			t.Fatalf("expected both forwarders to replay, got %d reused facts", reused)
		}
		run(t, nil, leaf, "leaf", barrel, 0, false)
		run(t, functioncache.New(redirected.Encode()), leaf, "leaf", barrel, 0, true)
	})

	const lookup = "db.user.findUnique({where: {id: key + OFFSET}})"
	withResult := func(expression string) string {
		return strings.Replace(query, lookup, expression, 1)
	}
	const holder = `class Holder { constructor(value: unknown) {} }`
	// Both walkers inspect constructor arguments and stop at the constructor boundary.
	const loader = `class Loader { constructor(id: number) { db.user.findUnique({where: {id}}); } }`
	const invoke = `function invoke(callback: () => Promise<object>) { return callback(); }`
	const terminal = `function terminal(key:number) { return key + OFFSET; }`
	const localTag = `const local = { $queryRaw(strings: TemplateStringsArray, value: number) { return value; } };`
	for _, sample := range []struct {
		name, helper, module string
		queries              int
		skipped              bool
	}{
		{"unchanged", leaf, "leaf", 0, true},
		{"ineligible short leaf", "export function load(key:number) { return key; }", "leaf", 0, false},
		{"extra call before forwarding", "export function load(key:number) { Math.abs(key); return terminal(key + OFFSET); }" + terminal, "leaf", 0, false},
		{"default call before forwarding", "export function load(key = Math.abs(1)) { return terminal(key + OFFSET); }" + terminal, "leaf", 0, false},
		{"same effect", strings.Replace(leaf, "key +", "key -", 1), "leaf", 0, true},
		{"changed effect", query, "leaf", 1, true},
		{"barrel redirected", leaf, "storage", 1, true},
		{"overload signature", "export function load(key:number):number;\n" + leaf, "leaf", 0, false},
		{"cycle", strings.Replace(leaf, "key + OFFSET", "load(key + OFFSET)", 1), "leaf", 0, false},
		{"constructor argument", withResult("new Holder("+lookup+")") + holder, "leaf", 1, false},
		{"constructor body only", withResult("new Loader(key + OFFSET)") + loader, "leaf", 0, true},
		{"invoked callback", withResult("invoke(() => "+lookup+")") + invoke, "leaf", 1, false},
		{"returned callback", withResult("() => " + lookup), "leaf", 0, false},
		{"Prisma tag", withResult("db.$queryRaw`SELECT ${key + OFFSET}`"), "leaf", 1, false},
		{"local tag", withResult("local.$queryRaw`SELECT ${key + OFFSET}`") + localTag, "leaf", 0, false},
		{"additional call", strings.Replace(leaf, "return", "Math.abs(key); return", 1), "leaf", 0, false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			clean := run(t, nil, sample.helper, sample.module, barrel, sample.queries, false)
			first := run(t, functioncache.New(nil), sample.helper, sample.module, barrel, sample.queries, sample.skipped)
			if !reflect.DeepEqual(clean, first) {
				t.Fatalf("clean %+v, first pass %+v", clean, first)
			}
			changed := run(t, functioncache.New(snapshot), sample.helper, sample.module, barrel, sample.queries, sample.skipped)
			if !reflect.DeepEqual(clean, changed) {
				t.Fatalf("clean %+v, incremental %+v", clean, changed)
			}
		})
	}
}
