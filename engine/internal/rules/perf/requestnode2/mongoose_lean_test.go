package requestnode2

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestMongooseLeanReturnContracts(t *testing.T) {
	for _, example := range []struct {
		name, body string
		contextual bool
	}{
		{"static", "schema.statics.byIds = function(ids) { return this.find(ids).select(fields).sort(sort); };", true},
		{"static single", "schema.statics.byId = function(id) { return this.findById(id); };", true},
		{"async static", "schema.statics.byIds = async function(ids) { return this.find(ids); };", false},
		{"different model", "schema.statics.byIds = function(ids) { return Other.find(ids); };", false},
		{"executed static", "schema.statics.byIds = function(ids) { return this.find(ids).exec(); };", false},
		{"list", "function list() { return Model.find().sort(sort); }", false},
		{"endpoint", "async function route() { return res.json(await Model.findOne()); }", false},
		{"parallel list", "Promise.all(ids.map(id => Model.findById(id)));", false},
		{"factory", "class App { list() { return this.read(() => Model.find()); } read(make) { return new QueryBuilder(make()).query; } }", true},
		{"filter", "function read(make) { return make().getFilter(); } read(() => Model.find());", true},
		{"count", "function read(make) { return make().countDocuments(); } read(() => Model.find());", true},
		{"lean", "function read(make) { return make().lean(); } read(() => Model.find());", true},
		{"mixed factory", "function read(make) { return flag ? make() : make().lean(); } read(() => Model.find());", false},
		{"disabled lean", "function read(make) { return make().lean(false); } read(() => Model.find());", false},
		{"disabled after lean", "function read(make) { return make().lean().lean(false); } read(() => Model.find());", false},
		{"disabled by options", "function read(make) { return make().lean().sort(sort).setOptions({lean:false}); } read(() => Model.find());", false},
		{"restored lean", "function read(make) { return make().lean(false).lean(); } read(() => Model.find());", true},
		{"restored by options", "function read(make) { return make().lean(false).setOptions({lean:true}); } read(() => Model.find());", true},
		{"projected then lean", "function read(make) { return make().select(fields).lean(); } read(() => Model.find());", true},
		{"async factory", "function read(make) { return make().lean(); } read(async () => Model.find());", false},
		{"hydrated", "async function load(): Promise<HydratedDocument<User>> { return Model.findOne(); }", true},
		{"interface", "async function load(): Promise<UserDocument | null> { return Model.findOne(); }", true},
		{"returned local", "async function load(): Promise<UserDocument | null> { const doc = await Model.findOne(); if (!doc) return null; return doc; }", true},
		{"unrelated document", "interface OtherDocument { id: string }; async function load(): Promise<OtherDocument> { return Model.findOne(); }", false},
		{"mixed return", "async function load(): Promise<UserDocument | User> { return Model.findOne(); }", false},
		{"serialized only", "async function load(): Promise<UserDocument> { res.json(await Model.findOne()); return other; }", false},
	} {
		t.Run(example.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"model.ts": "import type { Document as Base } from 'mongoose'; export interface UserDocument extends Base {}",
				"main.ts":  "import type { HydratedDocument } from 'mongoose'; import type { UserDocument } from './model'; " + example.body,
			})
			file := project.File(t, "main.ts")
			var reports []rule.Report
			context := &rule.Context{Program: project.Engine, Scan: project.Engine.Scan, File: file, Checker: project.Checker,
				Reporter: func(_ *rule.Context, report rule.Report) { reports = append(reports, report) },
			}
			tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
				if ast.IsCallExpression(node) {
					checkMongooseMissingLean(node, file, context)
				}
			})
			if len(reports) != 1 || (reports[0].ContextualReason != "") != example.contextual {
				t.Fatalf("wanted one finding, contextual=%v, got %+v", example.contextual, reports)
			}
		})
	}
}
