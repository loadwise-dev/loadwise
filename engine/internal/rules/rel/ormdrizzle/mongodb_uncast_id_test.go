package ormdrizzle_test

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/ormdrizzle"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestMongoDBLiteralMethods(t *testing.T) {
	checkMongoDBLines(t, `import { Collection, ObjectId } from "mongodb";
declare const input: string, method: "findOne";
declare const typed: Collection<{_id: ObjectId}>;
declare const inferred: Collection, strings: Collection<{_id: string}>;
typed["findOne"]({_id: input});
inferred["findOne"]({_id: new ObjectId(input)});
inferred.findOne({_id: input});
typed[method]({_id: input});
strings["findOne"]({_id: input});
typed["findOne"]({_id: new ObjectId(input)});
`, []int{5, 7})
}

func TestMongoDBPreservesOnlyOriginalAggregateIDs(t *testing.T) {
	checkMongoDBLines(t, `import { Collection, ObjectId } from "mongodb";
declare const input: string, stages: object[];
declare const typed: Collection<{_id: ObjectId}>, inferred: Collection;
typed.aggregate([{ $match: { _id: input } }, { $group: { _id: "$email" } }, { $match: { _id: input } }]);
typed.aggregate([{ $sort: { name: 1 } }, { $project: { _id: 1 } }, { $match: { _id: input } }]);
typed.aggregate([{ $addFields: { rank: 1 } }, { $project: { name: 1 } }, { $match: { _id: input } }]);
typed.aggregate([{ $project: { _id: "$email" } }, { $match: { _id: input } }]);
typed.aggregate([{ $set: { _id: { $toString: "$_id" } } }, { $match: { _id: input } }]);
typed.aggregate([{ $replaceRoot: { newRoot: "$profile" } }, { $match: { _id: input } }]);
typed.aggregate([...stages, { $match: { _id: input } }]);
inferred.aggregate([{ $group: { _id: "$owner" } }, { $match: { _id: new ObjectId(input) } }]);
inferred.findOne({ _id: input });
typed.aggregate([{ $lookup: { from: "orders", pipeline: [], as: "orders" } }, { $unwind: "$orders" }, { $match: { _id: input } }]);
typed.aggregate([{ $lookup: { from: "orders", pipeline: [], as: "_id" } }, { $match: { _id: input } }]);
typed.aggregate([{ $project: { _id: 0 } }, { $match: { _id: input } }]);
typed.aggregate([{ $set: { _id: "$_id" } }, { $match: { _id: input } }]);
`, []int{4, 5, 6, 13, 16})
}

func checkMongoDBLines(t *testing.T, source string, want []int) {
	t.Helper()
	const filename = "accounts.ts"
	project := testprogram.New(t, map[string]string{
		"node_modules/mongodb/index.d.ts": `
export class ObjectId { constructor(id: string) }
export class Collection<Document = {}> {
  findOne(filter: object): Promise<Document | null>;
  aggregate(stages: object[]): unknown;
}
`,
		filename: source,
	})
	file := project.File(t, filename)
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	var lines []int
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		lines = append(lines, tsx.ECMALine(file, tsx.Start(file, report.Node))+1)
	}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			ormdrizzle.MongodbUncastIdCheck(node, context)
		}
	})
	if !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}
