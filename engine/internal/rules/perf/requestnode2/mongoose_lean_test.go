package requestnode2

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestMongooseRepositoryHydrationProof(t *testing.T) {
	for _, example := range []struct {
		name, arguments, mutation, conversion string
		confirmed                             bool
		model, schema                         string
	}{
		{"omitted options", "filter", "", "", true, "private model: Model<Row> = RowModel;", ""},
		{"provided options", "filter, options", "", "", false, "private model: Model<Row> = RowModel;", ""},
		{"injected lean", "filter", "builder.lean();", "", false, "private model: Model<Row> = RowModel;", ""},
		{"assigned options", "filter", "options.enhance = configure;", "", false, "private model: Model<Row> = RowModel;", ""},
		{"custom conversion", "filter", "", "{ getters: true }", false, "private model: Model<Row> = RowModel;", ""},
		{"injected model", "filter", "", "", false, "constructor(private model: Model<Row>) {}", ""},
		{"schema virtual", "filter", "", "", false, "private model: Model<Row> = RowModel;", "schema.virtual('full');"},
		{"schema transform", "filter", "", "", false, "private model: Model<Row> = RowModel;", "schema.set('toObject', { transform: redact });"},
		{"assigned schema options", "filter", "", "", false, "private model: Model<Row> = RowModel;", "schema.options.toObject = { transform: redact };"},
		{"assigned transform", "filter", "", "", false, "private model: Model<Row> = RowModel;", "schema['options']['toObject'].transform = redact;"},
		{"assigned getters", "filter", "", "", false, "private model: Model<Row> = RowModel;", "schema.options.toObject.getters = true;"},
		{"JSON only transform", "filter", "", "", true, "private model: Model<Row> = RowModel;", "schema.options.toJSON = { transform: redact };"},
		{"read schema options", "filter", "", "", true, "private model: Model<Row> = RowModel;", "const configured = schema.options.toObject === options;"},
		{"shared schema options", "filter", "", "", false, "private model: Model<Row> = RowModel;", "export const options = { toObject: { virtuals: true } };"},
		{"schema plugin", "filter", "", "", false, "private model: Model<Row> = RowModel;", "schema.plugin(audit);"},
	} {
		t.Run(example.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"schema.ts": `import { Schema, model } from 'mongoose';
const schema = new Schema({ name: String });
export const RowModel = model('Row', schema);
` + example.schema,
				"main.ts": `import type { Model } from 'mongoose';
import { RowModel } from './schema';
class Repository {
  ` + example.model + `
  async findOne(filter, options: any = {}) {
    const { session, ...rest } = options;
    let builder = this.model.findOne(filter, null, rest.query).read('primary');
    if (session) builder.session(session);
    ` + example.mutation + `
    if (options.enhance) builder = options.enhance(builder);
    const doc = await builder;
    if (!doc) return null;
    return doc.toObject(` + example.conversion + `);
  }
  async get() { return this.findOne(` + example.arguments + `); }
}`,
			})
			file := project.File(t, "main.ts")
			var reports []rule.Report
			context := &rule.Context{Program: project.Engine, Scan: project.Engine.Scan, File: file, Checker: project.Checker,
				Reporter: func(_ *rule.Context, report rule.Report) { reports = append(reports, report) },
			}
			var caller *ast.Node
			tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
				if ast.IsCallExpression(node) && tsx.Text(file, node.Expression()) == "this.findOne" {
					caller = node
				}
			})
			if caller == nil {
				t.Fatal("repository call missing")
			}
			checkMongooseMissingLean(caller, file, context)
			if len(reports) != 1 {
				t.Fatalf("expected one repository finding, got %d", len(reports))
			}
			details := reports[0].Details
			confirmed := details != nil && details.String("confidence") == "confirmed" &&
				details.String("confidenceReason") == evidence.HydratedProjection
			if confirmed != example.confirmed {
				t.Fatalf("expected confirmed=%v, got %+v", example.confirmed, details)
			}
			// The fix builder skips confirmed repository conversions and contextual
			// findings. A wrapper returning a promise must never get a .lean() edit.
			wantContext := !example.confirmed
			if (reports[0].ContextualReason != "") != wantContext {
				t.Fatalf("expected only unconfirmed repository calls to be contextual, got %+v", reports[0])
			}
			reports = nil
			context.Scan.ProofOnlyRules = map[string]bool{"mongoose-missing-lean": true}
			checkMongooseMissingLean(caller, file, context)
			if (len(reports) != 0) != example.confirmed {
				t.Fatalf("proof-only scan returned %d findings, expected confirmed=%v", len(reports), example.confirmed)
			}
		})
	}
}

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
