package queryloopsguard

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/functioncache"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormormloop"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestServiceLeafRebinding(t *testing.T) {
	const wrapper = `import { loadRow } from './leaf.js';
 export function fetchRow(rowId: number) {
   const key = rowId + OFFSET;
   return loadRow(key);
 }`
	const leaf = `export function loadRow(key: number) {
   const value = key + OFFSET;
   return {id: value};
 }`
	const query = `import { PrismaClient } from '@prisma/client';
 const db = new PrismaClient();
 export async function loadRow(key: number) {
   const value = key + OFFSET;
   return db.user.findUnique({where:{id:value}});
 }`
	expand := func(text string) string { return strings.ReplaceAll(text, "OFFSET", strings.Repeat("1 + ", 80)+"1") }
	run := func(t *testing.T, previous []byte, forwarder, helper string, wantQueries int, wrapperHit, leafHit bool) []byte {
		t.Helper()
		project := testprogram.New(t, map[string]string{
			"node_modules/@prisma/client/index.d.ts": `export class PrismaClient {user:{findUnique(opts:object):Promise<object>}}`,
			"caller.ts": `import {fetchRow} from './forward.js';
 export async function controller(rows:{id:number}[]){for(const row of rows) await fetchRow(row.id)}`,
			"forward.ts": expand(forwarder), "leaf.ts": expand(helper), "storage.ts": expand(query),
		})
		caller := project.File(t, "caller.ts")
		call := testprogram.Find(caller, ast.IsCallExpression)
		declaration := ormormloop.ProjectServiceFunction(call, project.Checker)
		forwarded := testprogram.Find(project.File(t, "forward.ts"), ast.IsCallExpression)
		currentLeaf := ormormloop.ProjectServiceFunction(forwarded, project.Checker)
		if declaration == nil || currentLeaf == nil {
			t.Fatal("expected two project functions")
		}
		check := functioncache.New(previous)
		if check.Unchanged(ast.GetSourceFileOfNode(declaration), declaration, functioncache.SoleReturnCall) != wrapperHit ||
			check.Unchanged(ast.GetSourceFileOfNode(currentLeaf), currentLeaf, functioncache.NoCalls) != leafHit {
			t.Fatal("unexpected syntax fact hit")
		}
		project.Engine.Scan.Functions = functioncache.New(previous)
		context := &model.PerformanceRuleContext{Context: rule.NewContext(project.Engine.Scan, project.Engine, caller, "performance")}
		found := reachedOperations(call, declaration, context)
		if !found.complete || len(found.operations) != wantQueries || wantQueries != 0 && found.operations[0].family != "prisma" {
			t.Fatalf("got %+v, want %d current queries", found, wantQueries)
		}
		return project.Engine.Scan.Functions.Encode()
	}
	seed := run(t, nil, wrapper, leaf, 0, false, false)
	run(t, seed, wrapper, leaf, 0, true, true)
	edited := strings.Replace(leaf, "key +", "key -", 1)
	next := run(t, seed, wrapper, edited, 0, true, false)
	run(t, next, wrapper, edited, 0, true, true)
	run(t, seed, wrapper, query, 1, true, false)
	run(t, seed, strings.Replace(wrapper, "leaf.js", "storage.js", 1), leaf, 1, true, false)
}

func TestServiceLeafDoesNotCachePrunedCalls(t *testing.T) {
	for _, sample := range []struct{ name, parameter, statement string }{
		{"default", "key:number = init()", ""},
		{"nested", "key:number", "function later(){ update() }"},
		{"tag", "key:number", "sql`query`;"},
		{"catch", "key:number", "try {} catch { log() }"},
		{"second", "key:number", "before();"},
		{"argument", "key:number", ""},
	} {
		t.Run(sample.name, func(t *testing.T) {
			argument := "key"
			if sample.name == "argument" {
				argument = "normalize(key)"
			}
			text := "export function forward(" + sample.parameter + ") {\n" + sample.statement + "\nconst value = " + strings.Repeat("1 + ", 80) + "key; return load(" + argument + "); }"
			project := testprogram.New(t, map[string]string{"forward.ts": text})
			source := project.File(t, "forward.ts")
			declaration := testprogram.Find(source, ast.IsFunctionDeclaration)
			index := functioncache.New(nil)
			summarizeIndexed(declaration, project.Checker, project.FS, make(map[*ast.Node]*bodySummary), index)
			if len(index.Encode()) != 0 {
				t.Fatal("unexpected fact for a declaration containing another call or tag")
			}
		})
	}
}
