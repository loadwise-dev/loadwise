package ormormloop

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestDocumentUpdatePipelineIsNotABatch(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/mongodb/index.d.ts": `export class Collection {
			updateOne(filter: object, update: object[]): Promise<void>;
			updateMany(filter: object, update: object[]): Promise<void>;
		}`,
		"node_modules/mongoose/index.d.ts": `export class Model {
			updateOne(filter: object, update: object[]): Promise<void>;
			create(rows: object[]): Promise<void>;
		}`,
		"main.ts": `import { Collection } from "mongodb";
			import { Model } from "mongoose";
			async function update(collection: Collection, model: Model, ids: number[]) {
				for (const id of ids) {
					await collection.updateOne({ _id: id }, [{ $set: { active: true } }]);
					await collection.updateMany({ _id: { $in: ids } }, [{ $set: { id } }]);
					await model.updateOne({ _id: id }, [{ $set: { active: true } }]);
					await model.create([{ id }, { id: id + 1 }]);
				}
			}`,
	})
	main := project.File(t, "main.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, main, "perf")
	var findings []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		if report.RuleID == "orm-query-in-loop" {
			findings = append(findings, testprogram.Text(main, report.Node))
		}
	}
	tsx.ForEachDescendant(main.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			CheckOrmQuery(node, context)
		}
	})
	if !slices.Equal(findings, []string{"updateOne", "updateOne"}) {
		t.Fatalf("document writes = %v", findings)
	}
}
