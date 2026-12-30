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
	const filename = "accounts.ts"
	project := testprogram.New(t, map[string]string{
		"node_modules/mongodb/index.d.ts": `
export class ObjectId { constructor(id: string) }
export class Collection<Document = {}> { findOne(filter: object): Promise<Document | null> }
`,
		filename: `import { Collection, ObjectId } from "mongodb";
declare const input: string, method: "findOne";
declare const typed: Collection<{_id: ObjectId}>;
declare const inferred: Collection, strings: Collection<{_id: string}>;
typed["findOne"]({_id: input});
inferred["findOne"]({_id: new ObjectId(input)});
inferred.findOne({_id: input});
typed[method]({_id: input});
strings["findOne"]({_id: input});
typed["findOne"]({_id: new ObjectId(input)});
`,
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
	if want := []int{5, 7}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}
