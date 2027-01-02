package queryloopsguard

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/functioncache"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormormloop"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestForwardedMissingMiddleFact(t *testing.T) {
	const original = "export { arithmetic as load } from './math.js';"
	const redirected = "export { load } from './store.js';"
	projectFor := func(barrel string) *testprogram.Project {
		expand := func(text string) string { return strings.ReplaceAll(text, "OFFSET", strings.Repeat("1 + ", 80)+"1") }
		return testprogram.New(t, map[string]string{
			"node_modules/@prisma/client/index.d.ts": "export class PrismaClient { user: {findUnique(opts:object):Promise<object>} }",
			"barrel.ts":                              barrel,
			"math.ts":                                expand("export function arithmetic(id:number) { return id + OFFSET; }"),
			"store.ts": expand(`import {PrismaClient} from '@prisma/client';
				const db = new PrismaClient();
				export async function load(id:number) { return db.user.findUnique({where:{id:id + OFFSET}}); }`),
			"service.ts": expand(`import {load} from './barrel.js';
				import {arithmetic} from './math.js';
				export function fetchRow(id:number) { return forward(id + OFFSET); }
				function forward(id:number) { return load(id + OFFSET); }
				export function adjust(id:number) { return normalize(id + OFFSET); }
				function normalize(id:number) { return arithmetic(id + OFFSET); }`),
			"caller.ts": `import {fetchRow, adjust} from './service.js';
				export async function run(rows: number[]) {
					for (const id of rows) await fetchRow(id);
					for (const id of rows) await adjust(id);
				}`,
		})
	}

	// Model the retained subset directly. Which digest sampling drops depends on the file path.
	seed := projectFor(original)
	partial := functioncache.New(nil)
	for _, name := range []string{"fetchRow", "adjust", "normalize", "arithmetic"} {
		file, fact := "service.ts", functioncache.SoleReturnCall
		if name == "arithmetic" {
			file, fact = "math.ts", functioncache.NoCalls
		}
		source := seed.File(t, file)
		declaration := testprogram.Find(source, func(node *ast.Node) bool {
			return ast.IsFunctionDeclaration(node) && node.Name().Text() == name
		})
		if !partial.Remember(source, declaration, fact) {
			t.Fatalf("missing seed declaration %s", name)
		}
	}
	snapshot := partial.Encode()
	run := func(barrel string, index *functioncache.Index) reachedViaCall {
		t.Helper()
		project := projectFor(barrel)
		project.Engine.Scan.Functions = index
		caller := project.File(t, "caller.ts")
		context := &model.PerformanceRuleContext{Context: rule.NewContext(project.Engine.Scan, project.Engine, caller, "performance")}
		resolve := func(name string, skip bool) reachedViaCall {
			t.Helper()
			call := testprogram.Find(caller, func(node *ast.Node) bool {
				return ast.IsCallExpression(node) && node.Expression().Text() == name
			})
			declaration := ormormloop.ProjectServiceFunction(call, project.Checker)
			if declaration == nil {
				t.Fatalf("unresolved %s", name)
			}
			result := reachedOperations(call, declaration, context)
			omitted := functionSummariesOf(project.Program).summaries[declaration] == nil
			if omitted != skip {
				t.Fatalf("%s skipped generic traversal = %v, want %v", name, omitted, skip)
			}
			return result
		}
		result := resolve("fetchRow", index != nil)
		if sibling := resolve("adjust", index != nil); len(sibling.operations) != 0 {
			t.Fatalf("unexpected arithmetic operations %+v", sibling)
		}
		return result
	}

	for _, barrel := range []string{original, redirected} {
		index := functioncache.New(snapshot)
		warm := run(barrel, index)
		wantRecorded := 5 // The four retained facts plus the rebuilt middle link.
		if barrel == redirected {
			wantRecorded++ // The new read is reached in the same pass.
		}
		if previous, reused, recorded := index.Stats(); previous != 4 || reused != 4 || recorded != wantRecorded {
			t.Fatalf("expected 4/4/%d facts, got %d/%d/%d", wantRecorded, previous, reused, recorded)
		}
		if barrel == original {
			if len(warm.operations) != 0 {
				t.Fatalf("unexpected query before redirect: %+v", warm)
			}
			continue
		}
		cold := run(barrel, nil)
		if !reflect.DeepEqual(cold, warm) || len(warm.operations) != 1 {
			t.Fatalf("redirected uncached %+v, replay %+v", cold, warm)
		}
		query := warm.operations[0]
		if query.File != testprogram.Root+"/store.ts" || query.label != "user.findUnique" ||
			!slices.Equal(query.via, []string{"forward", "load"}) {
			t.Fatalf("expected the current target through the missing link, got %+v", query)
		}
	}
}
