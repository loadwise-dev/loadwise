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

func TestForwardedReadRechecksSchemaOnReplay(t *testing.T) {
	// Only the schema supplies the delegate. Keep all three functions
	// large enough to retain their syntax across the schema edits.
	offset := strings.Repeat("1 + ", 80) + "1"
	run := func(schemaModel string, index *functioncache.Index) (reachedViaCall, bool) {
		t.Helper()
		project := testprogram.New(t, map[string]string{
			"package.json":                           `{"name":"app"}`,
			"prisma/schema.prisma":                   "model " + schemaModel + " {\n  id Int @id\n}\n",
			"node_modules/@prisma/client/index.d.ts": "export declare class PrismaClient {}",
			"caller.ts": `import {fetchRow} from './service.js';
				export async function run(rows: number[]) { for (const id of rows) await fetchRow(id); }`,
			"service.ts": "import {load} from './store.js';\n" +
				"export function fetchRow(id:number) { return forward(id + " + offset + "); }\n" +
				"function forward(id:number) { return load(id + " + offset + "); }",
			"store.ts": "import {PrismaClient} from '@prisma/client';\ndeclare const db: PrismaClient;\n" +
				"export async function load(id:number) {\n  const key = id + " + offset + ";\n" +
				"  return db.user.findUnique({where:{id:key}});\n}",
		})
		project.Engine.Scan.Functions = index
		caller := project.File(t, "caller.ts")
		call := testprogram.Find(caller, ast.IsCallExpression)
		declaration := ormormloop.ProjectServiceFunction(call, project.Checker)
		if declaration == nil {
			t.Fatal("missing fetchRow")
		}
		context := &model.PerformanceRuleContext{Context: rule.NewContext(project.Engine.Scan, project.Engine, caller, "performance")}
		found := reachedOperations(call, declaration, context)
		return found, functionSummariesOf(project.Program).summaries[declaration] == nil
	}

	disabled, _ := run("User", nil)
	index := functioncache.New(nil)
	first, projected := run("User", index)
	if !projected || !reflect.DeepEqual(first, disabled) {
		t.Fatalf("first pass projected=%v, got %+v, disabled %+v", projected, first, disabled)
	}
	if _, reused, recorded := index.Stats(); reused != 0 || recorded != 3 {
		t.Fatalf("expected both wrappers and the leaf on first pass, reused %d, recorded %d", reused, recorded)
	}
	for _, schemaModel := range []string{"User", "Other", "User"} {
		clean, _ := run(schemaModel, nil)
		index = functioncache.New(index.Encode())
		warm, projected := run(schemaModel, index)
		if _, reused, _ := index.Stats(); reused != 3 {
			t.Fatalf("%s: expected replay of both wrappers and the leaf, got %d hits", schemaModel, reused)
		}
		if !reflect.DeepEqual(clean, warm) {
			t.Fatalf("%s: clean %+v, warm %+v", schemaModel, clean, warm)
		}
		if schemaModel == "Other" {
			if projected || len(warm.operations) != 0 {
				t.Fatalf("missing User delegate: projected=%v, result %+v", projected, warm)
			}
			continue
		}
		if !projected || len(warm.operations) != 1 {
			t.Fatalf("User delegate: projected=%v, result %+v", projected, warm)
		}
		query := warm.operations[0]
		if query.family != "prisma" || query.label != "user.findUnique" ||
			query.File != testprogram.Root+"/store.ts" || query.Line != 5 || query.Column != 18 ||
			!slices.Equal(query.via, []string{"forward", "load"}) {
			t.Fatalf("unexpected forwarded read %+v", query)
		}
	}
}
