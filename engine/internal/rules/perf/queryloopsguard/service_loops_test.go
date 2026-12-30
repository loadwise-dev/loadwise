package queryloopsguard

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestServiceLoopWithoutMongooseDeclarations(t *testing.T) {
	const source = `
import type { Model as Collection } from "mongoose";
import type { Model as Cache } from "./cache";
declare const method: "read";
class Store {
  constructor(protected rows: Collection<Record>, private cache: Cache<Record>) {}
  async lookup(id: number) {
    let cursor = this.rows.findOne({id}).read("primary");
    if (enhance) cursor = enhance(cursor);
    return await cursor;
  }
  async list(id: number) {
    const cursor = this.rows.find({id}).limit(3).lean();
    return await cursor.exec();
  }
  async modify(id: number) { await this.rows.updateMany({id}, {priority: 1}); }
  async unused(id: number) { const cursor = this.rows.find({id}); return cursor.toString(); }
  async shadowed(id: number) { const cursor = this.rows.find({id}); {const cursor = other; await cursor;} }
  async replaced(id: number) { let cursor = this.rows.find({id}); cursor = other; await cursor; }
  async condition(id: number) { let cursor = this.rows.find({id}); if (cursor = other) log(cursor); await cursor; }
  async deferred(id: number) { const cursor = this.rows.find({id}); return async () => await cursor; }
  async memory(id: number) { return await this.cache.findOne({id}); }
  async unrelated(id: number) { return await this.rows.describe({id}); }
}
class Reader extends Store {
  async read(id: number) { return this.lookup(id); }
  async run(ids: number[]) {
    for (const id of ids) {
      await this.read(id);
      await this.list(id);
      await this.modify(id);
      await this["read"](id);
      await this[method](id);
      await this["memory"](id);
      await this.unused(id);
      await this.shadowed(id);
      await this.replaced(id);
      await this.condition(id);
      await this.deferred(id);
      await this.memory(id);
      await this.unrelated(id);
    }
  }
}`
	project := testprogram.New(t, map[string]string{"store.ts": source})
	file := project.File(t, "store.ts")
	context := &model.PerformanceRuleContext{Context: rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")}
	var reported []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		reported = append(reported, report.Node.Text())
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			ServiceLoopsCheck(node, context)
		}
	}
	if want := []string{"read", "list", "modify", "read"}; !slices.Equal(reported, want) {
		t.Errorf("reported service calls %v, want %v", reported, want)
	}
}

func TestServiceOperationOrder(t *testing.T) {
	first := operation{model.EffectSite{File: "C:\\src\\模型.ts", Line: 9, Column: 2}, "pg", "db.query", []string{"lookup", "load"}}
	second := operation{model.EffectSite{File: "/src/other.ts", Line: 3, Column: 2}, "queue", "task.add", nil}
	third := operation{model.EffectSite{File: first.File, Line: 4, Column: 9}, "pg", "x.fetch", nil}
	fourth := operation{model.EffectSite{File: first.File, Line: 4, Column: 3}, "pg", "y.fetch", nil}
	last := operation{model.EffectSite{File: first.File, Line: 1, Column: 2}, "redis", "cache.get", nil}
	duplicate := first
	duplicate.family = "mysql2"
	duplicate.via = nil
	operations := distinctOperations([]operation{first, second, duplicate, third, fourth, last})
	if len(operations) != 5 || operations[0].family != "pg" || operationPath(operations) != "`lookup` -> `load`" || operationPath(operations[1:]) != "" {
		t.Fatalf("first site or its route changed: %#v", operations)
	}
	const want = "x.fetch, y.fetch, db.query in 模型.ts:4; task.add in other.ts:3 and 1 more"
	if got := describe(operations); got != want {
		t.Errorf("describe = %q, want %q", got, want)
	}
	if operations[0].Line != 9 {
		t.Error("describe reordered the related locations")
	}
	if got := batchAdvice(operations); got != "one batched query, one Redis pipeline or multi-key command, one `addBulk()`" {
		t.Errorf("mixed advice = %q", got)
	}
}

func TestServiceBatchAdvice(t *testing.T) {
	tests := []struct {
		operations []operation
		want       string
	}{
		{[]operation{{family: "mongoose", label: "db.LOAD"}, {family: "typeorm", label: "item.insertMany"}, {family: "prisma", label: "item.update"}}, "one `$in` read, one bulk write over `In(ids)`"},
		{[]operation{{family: "prisma", label: "db.Create"}}, "one bulk write over `{ in: ids }`"},
		{[]operation{{family: "unknown", label: "db.aggregate"}}, "one set-based read"},
		{[]operation{{family: "unknown", label: "db.save"}}, "one bulk write"},
		{[]operation{{family: "queue", label: "queue.add"}}, "one `addBulk()`"},
		{[]operation{{family: "prisma", label: "db.$transaction"}}, "one batched query"},
	}
	for _, test := range tests {
		if got := batchAdvice(test.operations); got != test.want {
			t.Errorf("batchAdvice(%v) = %q, want %q", test.operations, got, test.want)
		}
	}
}

func TestServiceOperationNouns(t *testing.T) {
	tests := []struct {
		families []string
		count    int
		want     string
	}{
		{[]string{"redis"}, 1, "Redis command"},
		{[]string{"pg", "queue", "redis"}, 3, "queue and Redis and database calls"},
		{[]string{"redis", "prisma"}, 2, "database and Redis calls"},
		{[]string{"prisma"}, 1, "database call"},
		{[]string{"queue"}, 1, "queue call"},
	}
	for _, test := range tests {
		if got := operationNoun(jskit.NewSet(test.families...), test.count); got != test.want {
			t.Errorf("operationNoun(%v, %d) = %q, want %q", test.families, test.count, got, test.want)
		}
	}
}

func TestServiceReceiverAndLocation(t *testing.T) {
	const source = "let x = 0;\u2028/*😀*/ (db.users as Client).filter().select().find();"
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/service.ts", Path: "/service.ts"}, source, core.ScriptKindTS)
	call := file.Statements.Nodes[1].Expression()
	access := call.Expression()
	if got := receiverLabel(access.Expression()); got != "users" {
		t.Fatalf("receiverLabel = %q", got)
	}
	site := operationAt(file, access.Name(), "pg", "users.find")
	wantColumn := jskit.Length("/*😀*/ (db.users as Client).filter().select().") + 1
	if site.Line != 2 || site.Column != wantColumn {
		t.Fatalf("location = %d:%d, want 2:%d", site.Line, site.Column, wantColumn)
	}
}

func TestServiceCallbackExecution(t *testing.T) {
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"load((() => db.read()));", true},
		{"memoiseResult(() => db.read());", false},
		{"clientCache.wrap(function(){ db.get() });", false},
		{"clientCache['wrap'](function(){ db.get() });", false},
		{"helpers['memoiseResult'](() => db.read());", false},
		{"client['wrap'](function(){ db.get() });", true},
		{"client.wrap(function(){ db.get() });", true},
		{"const later = () => db.read();", false},
	} {
		file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/service.ts", Path: "/service.ts"}, test.source, core.ScriptKindTS)
		found := false
		for _, node := range tsx.Preorder(file) {
			if ast.IsArrowFunction(node) || ast.IsFunctionExpression(node) {
				found = true
				if got := runsWithBody(node); got != test.want {
					t.Errorf("runsWithBody(%q) = %t", test.source, got)
				}
			}
		}
		if !found {
			t.Errorf("missing callback in %q", test.source)
		}
	}
}
