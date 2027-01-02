package orminstance

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parseORMPattern(source string) *ast.SourceFile {
	const name = "/orm-pattern.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: name}, source, core.ScriptKindTS)
}

func TestInsertedIdQuery(t *testing.T) {
	for _, example := range []struct {
		insert, declaration, alias string
	}{
		{"db.insert(users).values({name})", "const row = await db.execute(sql`\u00a0SeLeCt last_INSERT_id ( ) As _Key9;\n`)", "_Key9"},
		{"db.insert(users).values({})", "const row = await db.execute(sql`select last_insert_id() id`)", "id"},
		{"db.insert(users).values({})", "const row = await db.execute(sql`select last_insert_id() 1id`)", ""},
		{"db.insert(users).values({})", "const row = await db.execute(sql`select last_insert_id() id, name`)", ""},
		{"db.insert(users).values({})", "const row = await db.execute(sql`select last_insert_id() ${id}`)", ""},
		{"db.insert(users).values({})", "let row = await db.execute(sql`select last_insert_id() id`)", ""},
		{"db.insert(users).values({})", "const row = await db.execute(sql`select last_insert_id() id`), other = 1", ""},
		{"db.insert(users).values({})", "const row = await db?.execute(sql`select last_insert_id() id`)", ""},
		{"tx.insert(users).values({})", "const row = await db.execute(sql`select last_insert_id() id`)", ""},
		{"db.insert(users).values([{}])", "const row = await db.execute(sql`select last_insert_id() id`)", ""},
		{"db.insert(users).values({}); other()", "const row = await db.execute(sql`select last_insert_id() id`)", ""},
	} {
		file := parseORMPattern("async function run() { await " + example.insert + "; " + example.declaration + "; return row }")
		var found *insertedIdSite
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) && calledName(node) == "execute" {
				found = insertedIdQuery(node)
				break
			}
		}
		if example.alias == "" {
			if found != nil {
				t.Errorf("unexpected match in %s", file.Text())
			}
			continue
		}
		if found == nil || found.alias != example.alias || found.next == nil || !ast.IsReturnStatement(found.next) ||
			found.table.Text() != "users" || found.receiver.Text() != "db" {
			t.Errorf("expected alias %q and following return in %s, got %+v", example.alias, file.Text(), found)
		}
	}
}

func TestMongooseSchemaPatterns(t *testing.T) {
	for _, example := range []struct {
		schema           string
		stringID, custom bool
	}{
		{"{ _id: {required: true, type: mongoose.Schema.Types.String} }", true, false},
		{"{ _id:\u00a0'String', toJSON: {} }", true, true},
		{"{other_id: String, _id: Stringify}", false, false},
		{"schema.set( 'toObject', options)", false, true},
		{"schema.methods.toJSON = redact", false, true},
		{"schema.methods.toJSONSafe = redact", false, false},
	} {
		context := saveContext(t, "const fields = "+example.schema)
		fields := testprogram.Find(context.File, ast.IsVariableDeclaration).Initializer()
		if hasStringID(fields, context.Checker) != example.stringID || plainOutputCustomization.Test(example.schema) != example.custom {
			t.Errorf("unexpected match for %q", example.schema)
		}
	}
}

func TestMongooseAggregateUsesRootID(t *testing.T) {
	const filename = "accounts.ts"
	project := testprogram.New(t, map[string]string{
		"node_modules/mongoose/index.d.ts": `
export class Schema { constructor(fields: object) }
export class Model { aggregate(pipeline: object[]): unknown }
export function model(name: string, schema: Schema): Model;
`,
		filename: `import { model, Schema } from "mongoose";
declare const input: string;
const nested = model("Nested", new Schema({ items: [{ _id: String }] }));
const root = model("Root", new Schema({ "_id": String }));
const fields = { ["_id"]: { "type": String } };
const configured = model("Configured", new Schema(fields));
nested.aggregate([{ $match: { _id: input } }]);
root.aggregate([{ $match: { _id: input } }]);
configured.aggregate([{ $match: { _id: input } }]);
nested.aggregate([{ $group: { _id: "$name" } }, { $match: { _id: input } }]);
`,
	})
	file := project.File(t, filename)
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	var lines []int
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		lines = append(lines, tsx.ECMALine(file, tsx.Start(file, report.Node))+1)
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			MongoosePatternsCheck(node, context)
		}
	}
	if want := []int{7}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}

func TestMongooseChangesId(t *testing.T) {
	for _, example := range []struct {
		stage   string
		changed bool
	}{
		{"$project: {_id: 1}", false},
		{"$project: {_id: true}", false},
		{"$project: {_id: '1'}", true},
		{"$project: {_id: 0}", true},
		{"$set: {_id: 1}", true},
		{"$set: {['_id']: 1}", true},
		{"$project: {['_id']: 1}", false},
		{"$set: {[field]: 'text'}", true},
		{"['$group']: {_id: 1}", true},
		{"$addFields: {other: 1}", false},
		{"$addFields: {...fields}", true},
		{"$match: {_id: 'id'}, $group: {}", true},
		{"...stage", true},
	} {
		stage := parseORMPattern("({" + example.stage + "})").Statements.Nodes[0].Expression()
		if changesId(stage) != example.changed {
			t.Errorf("unexpected _id change for %q", example.stage)
		}
	}
}

func TestMongooseUnresolvedStoredResult(t *testing.T) {
	context := saveContext(t, "async function run() { const item = await Model.findOne(); return item?.toObject() }")
	var query *ast.Node
	for _, node := range tsx.Preorder(context.File) {
		if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) && node.Expression().Name().Text() == "findOne" {
			query = node
			break
		}
	}
	if query == nil {
		t.Fatal("expected findOne call")
	}
	if hydratesOnlyToConvert(query, context.Checker, replayResultReferences(context.Checker, "item")) {
		t.Error("unresolved result was treated as a conversion")
	}
	if !hydratesOnlyToConvert(query, context.Checker, replayResultReferences(context.Checker, "another")) {
		t.Error("an unrelated unresolved name hid the result")
	}
	if !hydratesOnlyToConvert(query, context.Checker, resultReferencesOf(context.Checker)) {
		t.Error("the checker no longer resolves the stored result after replay")
	}
}

func TestMongooseHydrationChain(t *testing.T) {
	for _, example := range []struct {
		chain     string
		converted bool
	}{
		{"(await Model.findById(id).select('name').exec())?.toJSON()", true},
		{"(await Model.findById(id).select('name').lean().exec()).toObject()", false},
		{"(await Model.findById(id).lean(false)).toObject()", true},
		{"(await Model.findById(id).lean().lean(false)).toObject()", true},
		{"(await Model.findById(id).lean(false).lean()).toObject()", false},
		{"(await Model.findById(id).lean().setOptions({lean:false})).toObject()", true},
		{"(await Model.findById(id).lean(false).setOptions({lean:true})).toObject()", false},
		{"(await Model.findById(id).lean(flag)).toObject()", false},
		{"(await Model.findById(id).lean(false).setOptions(opts)).toObject()", false},
		{"(await Model.findById(id, {lean:true})).toObject()", true},
		{"(await Model.findById(id, null, {lean:true})).toObject()", false},
		{"(await Model.findById(id, null, {lean:true}).lean(false)).toObject()", true},
		{"(await Model.findById(id).setOptions({lean:true, ...{lean:false}})).toObject()", true},
		{"(await Model.findById(id).setOptions({lean:false, ...{lean:true}})).toObject()", false},
		{"(await Model.findOne()).toObject({virtuals:true})", false},
		{"(await Model.find()).map(doc => doc.toObject())", true},
		{"(await Model.find()).map(doc => other.toObject())", false},
		{"(await Model.find()).map(doc => {return doc.toObject()})", false},
	} {
		file := parseORMPattern("async function run() { return " + example.chain + " }")
		var query *ast.Node
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) {
				receiver := node.Expression().Expression()
				if ast.IsIdentifier(receiver) && receiver.Text() == "Model" {
					query = node
					break
				}
			}
		}
		if query == nil || hydratesOnlyToConvert(query, nil, nil) != example.converted {
			t.Errorf("unexpected conversion result for %q", example.chain)
		}
	}
}

func TestMongooseHydrationOptions(t *testing.T) {
	context := saveContext(t, `
		async function run(runtimeFlag: boolean) {
			const disabled = false;
			const opts = {lean: true};
			const explicit = {lean: false};
			(await Model.findOne().lean(disabled)).toObject();
			(await Model.findOne().lean(runtimeFlag)).toObject();
			(await Model.findOne({}, null, opts)).toObject();
			(await Model.findOne().setOptions(explicit)).toObject();
			(await (Model.findOne().lean()).lean(false)).toObject();
			(await (Model.findOne().lean(false)).lean()).toObject();
		}
	`)
	t.Cleanup(context.Program.Track())
	expected := []bool{true, false, false, true, true, false}
	checked := 0
	for _, node := range tsx.Preorder(context.File) {
		if !ast.IsCallExpression(node) || !ast.IsPropertyAccessExpression(node.Expression()) || node.Expression().Name().Text() != "findOne" {
			continue
		}
		if got := hydratesOnlyToConvert(node, context.Checker, resultReferencesOf(context.Checker)); got != expected[checked] {
			t.Errorf("query %d reports hydration = %v, want %v", checked, got, expected[checked])
		}
		checked++
	}
	if checked != len(expected) {
		t.Fatalf("checked %d queries, want %d", checked, len(expected))
	}
}

func TestMongooseMatchFilter(t *testing.T) {
	for _, example := range []struct {
		stage  string
		uncast bool
	}{
		{"$match: {_id: 'plain'}", true},
		{"$match: {_id: `id-${name}`}", true},
		{"$match: {_id: new Types.ObjectId(id)}", false},
		{"$match: {_id: ObjectId.createFromHexString(id)}", false},
		{"$match: {_id: {$in: ['plain']}}", false},
		{"$match: {}, $match: {_id: 'second'}", true},
		{"$match, $match: {_id: 'second'}", true},
		{"$match: {_id: 'first'}, $match: {}", false},
		{"$match: {_id: 'ignored', _id: new Types.ObjectId(id)}", false},
		{"$match: {_id: 'ignored', ...{_id: new Types.ObjectId(id)}}", false},
		{"$match: {_id: 'unknown', ...options}", false},
		{"$match: {_id: 'unknown', [key]: new Types.ObjectId(id)}", false},
		{"$match: {...options, _id: 'final'}", true},
		{"['$match']: {['_id']: 'plain'}", true},
	} {
		stage := parseORMPattern("({" + example.stage + "})").Statements.Nodes[0].Expression()
		found := false
		if filter := matchFilter(stage); !changesId(stage) && filter != nil {
			value := idValue(filter)
			found = value != nil && isUncastStringId(value, nil)
		}
		if found != example.uncast {
			t.Errorf("unexpected uncast ID result for %q", example.stage)
		}
	}
}

func TestMongooseOverrideReceiver(t *testing.T) {
	for _, example := range []struct {
		expression string
		override   bool
	}{
		{"schema.set('toJSON', options)", true},
		{"schema.methods.toObject = override", true},
		{"schema.methods.toObject ||= override", false},
		{"schema.set('toJSONSafe', options)", false},
		{"schema.toJSON = override", false},
	} {
		expression := parseORMPattern(example.expression).Statements.Nodes[0].Expression()
		receiver := overrideReceiver(expression)
		if (receiver != nil) != example.override || (receiver != nil && receiver.Text() != "schema") {
			t.Errorf("unexpected override receiver for %q", example.expression)
		}
	}
}
