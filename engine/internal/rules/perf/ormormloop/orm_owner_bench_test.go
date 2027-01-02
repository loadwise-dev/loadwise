package ormormloop

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestOrmOwnerSourceFallback(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"main.ts": `export function read(local: {find(): unknown}, dynamic: any, table: any) {
			local.find();
			dynamic.find();
			table("items");
		}`,
	})
	file := project.File(t, "main.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
	want := map[string]resolvedOrmOwner{
		"local.find":   {},
		"dynamic.find": {recognisedFromSource: true},
		"table":        {},
	}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if !ast.IsCallExpression(node) {
			return
		}
		access := node.Expression()
		var property, member *ast.Node
		if ast.IsPropertyAccessExpression(access) {
			property, member = access, access.Name()
		}
		name := tsx.Text(file, access)
		if got := resolveOrmOwner(access, property, member, context); got != want[name] {
			t.Errorf("%s: got %+v, want %+v", name, got, want[name])
		}
		delete(want, name)
	})
	if len(want) != 0 {
		t.Fatalf("missing calls: %v", want)
	}
}

func BenchmarkResolveOrmOwner(b *testing.B) {
	project := testprogram.New(b, map[string]string{
		"node_modules/typeorm/index.d.ts": "export interface Repository { find(): unknown }",
		"stub.d.ts":                       `declare module "@mikro-orm/core" { export interface EntityManager { find(): unknown } }`,
		"main.ts": `import type { Repository } from "typeorm";
import type { EntityManager } from "@mikro-orm/core";
export function read(local: {find(): unknown}, dynamic: any, repo: Repository, manager: EntityManager) {
  local.find();
  dynamic.find();
  repo.find();
  manager.find();
}`,
	})
	file := project.File(b, "main.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
	for _, sample := range []struct {
		receiver string
		want     resolvedOrmOwner
	}{
		{"local", resolvedOrmOwner{}},
		{"dynamic", resolvedOrmOwner{recognisedFromSource: true}},
		{"repo", resolvedOrmOwner{owner: "TypeORM"}},
		{"manager", resolvedOrmOwner{owner: "MikroORM"}},
	} {
		b.Run(sample.receiver, func(b *testing.B) {
			access := testprogram.Find(file, func(node *ast.Node) bool {
				return ast.IsPropertyAccessExpression(node) && tsx.Text(file, node.Expression()) == sample.receiver
			})
			if access == nil {
				b.Fatal("missing property access")
			}
			member := access.Name()
			if got := resolveOrmOwner(access, access, member, context); got != sample.want {
				b.Fatalf("got %+v, want %+v", got, sample.want)
			}
			b.ReportAllocs()
			for b.Loop() {
				resolveOrmOwner(access, access, member, context)
			}
		})
	}
}
