package scopemongoose

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const mongooseStub = `export interface Schema { pre(event: string, callback: () => void): void; }
export declare function model(name: string, schema?: unknown): { find(filter?: unknown): unknown };
declare const mongoose: { model: typeof model };
export default mongoose;
`

// findReceiver is the receiver of the first `.find(...)` or `.findAll(...)` call of the file.
func findReceiver(t *testing.T, sourceFile *ast.SourceFile, method string) *ast.Node {
	t.Helper()
	call := testprogram.Find(sourceFile, func(node *ast.Node) bool {
		return ast.IsCallExpression(node) && methodName(node) == method
	})
	if call == nil {
		t.Fatalf("no %s call", method)
	}
	return secmisc.ReceiverOf(call)
}

func TestModelTargetOfADefaultExportedModel(t *testing.T) {
	for name, declaration := range map[string]string{
		"direct":   `export default mongoose.model("Invoice", {});`,
		"fallback": `declare const models: any; export default models.Invoice || mongoose.model("Invoice", {});`,
		"variable": `const Invoice = mongoose.model("Invoice", {}); export default Invoice;`,
	} {
		t.Run(name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"package.json":                       `{"type":"module"}`,
				"node_modules/mongoose/index.d.ts":   mongooseStub,
				"node_modules/mongoose/package.json": `{"name":"mongoose","types":"index.d.ts"}`,
				"model.ts":                           "import mongoose from \"mongoose\";\n" + declaration,
				"use.ts":                             "import Invoice from \"./model.js\";\nInvoice.find({});",
			})
			target := modelTarget(project.FS, findReceiver(t, project.File(t, "use.ts"), "find"), project.Checker)
			if target == nil || target.name != "Invoice" {
				t.Fatalf("target = %+v", target)
			}
		})
	}
}

func TestSequelizeModelTarget(t *testing.T) {
	const stub = `export declare class Model { static init(attributes: object, options: object): void; static findAll(options?: object): void; }
export declare class Sequelize { define(name: string, attributes: object, options?: object): typeof Model; }
`
	const header = "import { Model, Sequelize } from \"sequelize\";\ndeclare const sequelize: Sequelize;\n"
	cases := map[string]struct {
		source string
		scoped bool
	}{
		"own name":                 {`class Invoice extends Model {} Invoice.init({}, { sequelize, defaultScope: {} });`, true},
		"this in a static method":  {`class Invoice extends Model { static setup() { this.init({}, { sequelize, defaultScope: {} }); } }`, true},
		"super in a static method": {`class Invoice extends Model { static setup() { super.init({}, { sequelize, defaultScope: {} }); } }`, true},
		"this of another class":    {`class Invoice extends Model {} class Other extends Model { static setup() { this.init({}, { sequelize, defaultScope: {} }); } }`, false},
		"this in a plain function": {`class Invoice extends Model { static setup() { function later(this: typeof Model) { this.init({}, { sequelize, defaultScope: {} }); } } }`, false},
		"no default scope":         {`class Invoice extends Model { static setup() { this.init({}, { sequelize }); } }`, false},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"node_modules/sequelize/index.d.ts": stub,
				"a.ts":                              header + test.source + "\nInvoice.findAll();",
			})
			target := sequelizePolicyModelTarget(findReceiver(t, project.File(t, "a.ts"), "findAll"), project.Checker)
			if target == nil || target.name != "Invoice" || target.scoped != test.scoped {
				t.Fatalf("target = %+v, want scoped %v", target, test.scoped)
			}
		})
	}
}

func TestSequelizeDefaultExportedDefine(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"package.json": `{"type":"module"}`,
		"node_modules/sequelize/index.d.ts": `export declare class Model { static findAll(options?: object): void; }
export declare class Sequelize { define(name: string, attributes: object, options?: object): typeof Model; }
`,
		"model.ts": "import { Sequelize } from \"sequelize\";\ndeclare const sequelize: Sequelize;\nexport default sequelize.define(\"Invoice\", {});",
		"use.ts":   "import Invoice from \"./model.js\";\nInvoice.findAll();",
	})
	target := sequelizePolicyModelTarget(findReceiver(t, project.File(t, "use.ts"), "findAll"), project.Checker)
	if target == nil || target.name != "Invoice" {
		t.Fatalf("target = %+v", target)
	}
}

// A model compiled by `export default` keeps its schema's middleware: without it a scoping hook would be missed.
func TestLocalModelSchemaOfAnExportedModel(t *testing.T) {
	for _, compile := range []string{`export default model("Invoice", schema);`, `module.exports = model("Invoice", schema);`, `exports.Invoice = model("Invoice", schema);`} {
		project := testprogram.New(t, map[string]string{
			"model.ts": "declare function model(name: string, schema: object): object;\ndeclare const module: { exports: object };\ndeclare const exports: { Invoice: object };\nconst schema = {};\n" + compile,
		})
		compilation := testprogram.Find(project.File(t, "model.ts"), ast.IsCallExpression)
		if found := localModelSchema(compilation, project.Checker); found == nil || found.name.Text() != "schema" {
			t.Errorf("%s: schema = %+v", compile, found)
		}
	}
}
