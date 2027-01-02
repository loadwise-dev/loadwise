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

func TestForwardedReadUsesCurrentReceiverAndLocation(t *testing.T) {
	const client = "const db = new PrismaClient();"
	const read = "export async function load(id:number) { const key = id + OFFSET; return db.user.findUnique({where:{id:key}}); }"
	expand := func(text string) string { return strings.ReplaceAll(text, "OFFSET", strings.Repeat("1 + ", 80)+"1") }
	run := func(t *testing.T, receiver, helper string, index *functioncache.Index, skip bool) reachedViaCall {
		t.Helper()
		project := testprogram.New(t, map[string]string{
			"node_modules/@prisma/client/index.d.ts": `export class PrismaClient {
				user:{findUnique(opts:object):Promise<object>;findFirst(opts:object):Promise<object>;update(opts:object):Promise<object>};
			}`,
			"caller.ts": `import { fetchRow } from './service.js';
				export async function run(rows: number[]) { for (const id of rows) await fetchRow(id); }`,
			"service.ts": expand(`import {load} from './store.js';
				export function fetchRow(id:number) { return forward(id + OFFSET); }
				function forward(id:number) { return load(id + OFFSET); }`),
			"client.ts": "import {PrismaClient} from '@prisma/client'; export " + client,
			"adapter.ts": `import {PrismaClient} from '@prisma/client';
				const store = new PrismaClient();
				class Users {
					async findUnique(opts:object) { return store.user.findFirst(opts); }
				}
				export const db = {user: new Users()};`,
			"store.ts": "import {PrismaClient} from '@prisma/client';\n" + receiver + "\n" + expand(helper),
		})
		project.Engine.Scan.Functions = index
		caller := project.File(t, "caller.ts")
		call := testprogram.Find(caller, ast.IsCallExpression)
		declaration := ormormloop.ProjectServiceFunction(call, project.Checker)
		if declaration == nil {
			t.Fatal("missing wrapper")
		}
		context := &model.PerformanceRuleContext{Context: rule.NewContext(project.Engine.Scan, project.Engine, caller, "performance")}
		found := reachedOperations(call, declaration, context)
		if omitted := functionSummariesOf(project.Program).summaries[declaration] == nil; omitted != skip {
			t.Fatalf("skipped generic traversal = %v, want %v", omitted, skip)
		}
		return found
	}
	// Neither the forwarders nor their terminal read need a previous snapshot.
	seed := functioncache.New(nil)
	disabled := run(t, client, read, nil, false)
	if first := run(t, client, read, seed, true); !reflect.DeepEqual(disabled, first) {
		t.Fatalf("disabled %+v, first pass %+v", disabled, first)
	}
	snapshot := seed.Encode()
	for _, sample := range []struct {
		name, receiver, helper string
		skip                   bool
	}{
		{"read", client, read, true},
		{"moved", "\n\n" + client, read, true},
		{"edited", client, strings.Replace(read, "findUnique", "findFirst", 1), true},
		{"lookalike", "const db = {user:{findUnique: (opts:object) => opts}};", read, false},
		{"borrowed", "declare const db: {user: PrismaClient['user']};", read, false},
		{"write", client, strings.Replace(read, "findUnique", "update", 1), false},
		{"lazy", client, strings.Replace(read, "async ", "", 1), false},
		{"optional receiver", client, strings.Replace(read, "db.user", "db?.user", 1), false},
		{"optional member", client, strings.Replace(read, "user.findUnique", "user?.findUnique", 1), false},
		{"optional call", client, strings.Replace(read, "findUnique(", "findUnique?.(", 1), false},
		{"argument call", client, strings.Replace(read, "id:key", "id:Math.abs(key)", 1), false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			cold := run(t, sample.receiver, sample.helper, nil, false)
			index := functioncache.New(snapshot)
			warm := run(t, sample.receiver, sample.helper, index, sample.skip)
			if !reflect.DeepEqual(cold, warm) {
				t.Fatalf("uncached %+v, cached %+v", cold, warm)
			}
			if sample.helper == read {
				if _, reused, _ := index.Stats(); reused != 3 {
					t.Fatalf("expected all three syntax hits, got %d", reused)
				}
			}
			if sample.skip && (!warm.deep || warm.complete || len(warm.operations) != 1 ||
				warm.operations[0].Access != model.QueryRead || warm.operations[0].IDParameter != nil ||
				!slices.Equal(warm.operations[0].via, []string{"forward", "load"})) {
				t.Fatalf("unexpected projection %+v", warm)
			}
			again := run(t, sample.receiver, sample.helper, functioncache.New(index.Encode()), sample.skip)
			if !reflect.DeepEqual(cold, again) {
				t.Fatalf("uncached %+v, second replay %+v", cold, again)
			}
		})
	}

	t.Run("redirect and restore client import", func(t *testing.T) {
		previous := snapshot
		for _, step := range []struct {
			module, label, file string
			via                 []string
			skip                bool
		}{
			{"client", "user.findUnique", "store.ts", []string{"forward", "load"}, true},
			{"adapter", "user.findFirst", "adapter.ts", []string{"forward", "load", "Users.findUnique"}, false},
			{"client", "user.findUnique", "store.ts", []string{"forward", "load"}, true},
		} {
			// Only the import changes. The previous declaration shape must not pin its target.
			receiver := "import {db} from './" + step.module + ".js';"
			cold := run(t, receiver, read, nil, false)
			index := functioncache.New(previous)
			warm := run(t, receiver, read, index, step.skip)
			if !reflect.DeepEqual(cold, warm) || len(warm.operations) != 1 {
				t.Fatalf("%s: uncached %+v, cached %+v", step.module, cold, warm)
			}
			query := warm.operations[0]
			if query.label != step.label || query.File != testprogram.Root+"/"+step.file ||
				!slices.Equal(query.via, step.via) || query.IDParameter != nil {
				t.Fatalf("%s: unexpected query %+v", step.module, query)
			}
			previous = index.Encode()
		}
	})
}
