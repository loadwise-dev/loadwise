package ormormloop

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestMongooseMaxTimeMSLoopReads(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/mongoose/index.d.ts": `export class Query {
			session(transaction: object): this;
			maxTimeMS(milliseconds: number): this;
			exec(): Promise<unknown>;
			then: Promise<unknown>["then"];
		}
		export class Model {
			findById(id: string): Query;
			find(filter: object): Query;
		}`,
		"main.ts": `import { Model } from "mongoose";
		declare const local: { maxTimeMS(milliseconds: number): Promise<void> };
		async function load(model: Model, ids: string[], transaction: object) {
			for (const id of ids) {
				await model.findById(id).session(transaction).maxTimeMS(500);
				await model.findById(id).maxTimeMS(500).exec();
				const builder = model.findById(id).maxTimeMS(500);
				await model.find({ _id: { $in: ids } }).maxTimeMS(500);
				await local.maxTimeMS(500);
			}
		}`,
	})
	main := project.File(t, "main.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, main, "perf")
	var findings []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		if report.RuleID == "orm-query-in-loop" {
			findings = append(findings, testprogram.Text(main, report.Node.Parent.Parent))
		}
	}
	for _, node := range tsx.Preorder(main) {
		if ast.IsCallExpression(node) {
			CheckOrmQuery(node, context)
		}
	}
	want := []string{"model.findById(id).session(transaction).maxTimeMS(500)", "model.findById(id).maxTimeMS(500).exec()"}
	if !slices.Equal(findings, want) {
		t.Fatalf("Mongoose reads = %q, want %q", findings, want)
	}
}
