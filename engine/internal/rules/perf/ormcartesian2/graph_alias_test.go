package ormcartesian2

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestJoinedGraphObjectAliases(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/objection/index.d.ts": `export declare class Model {
   static query(): QueryBuilder
   static HasManyRelation: unknown
   static BelongsToOneRelation: unknown
  }
  export interface QueryBuilder {
   withGraphJoined(value:unknown): this
   clearWithGraph(): this
  }`,
		"graphs.ts": `import {Model} from 'objection'
 declare function mutate(graph: unknown): void
 class Owner extends Model {
   static relationMappings={
     pets:{relation:Model.HasManyRelation},
     movies:{relation:Model.HasManyRelation},
     parent:{relation:Model.BelongsToOneRelation, modelClass:Owner},
   }
 }
 Owner.query().withGraphJoined({pets:true,movies:true})
 const pair={pets:true,movies:true} as const
 Owner.query().withGraphJoined(pair)
 const graph={pets:true,movies:true}
 const alias=graph
 Owner.query().withGraphJoined(alias)
 let dynamic={pets:true,movies:true}
 Owner.query().withGraphJoined(dynamic)
 const changed={pets:true,movies:true}
 changed.pets=false
 Owner.query().withGraphJoined(changed)
 const escaped={pets:true,movies:true}
 mutate(escaped)
 Owner.query().withGraphJoined(escaped)
 export const external={pets:true,movies:true}
 Owner.query().withGraphJoined(external)
 const one={pets:true}
 Owner.query().withGraphJoined(one)
 const cleared={pets:true,movies:true}
 Owner.query().withGraphJoined(cleared).clearWithGraph()
 const nested={parent:{pets:true,movies:true}}
 const child=nested.parent
 child.movies=false
 Owner.query().withGraphJoined(nested)
 const safeNested={parent:{pets:true,movies:true}}
 Owner.query().withGraphJoined(safeNested)
 `,
	})
	file := project.File(t, "graphs.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	var got []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		call := tsx.Parent(tsx.Parent(report.Node))
		got = append(got, testprogram.Text(file, tsx.Arguments(call)[0]))
	}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			CartesianJoinedGraphsCheck(context, node)
		}
	})
	if want := []string{"{pets:true,movies:true}", "pair", "alias", "safeNested"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}
