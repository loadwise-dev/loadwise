package queryloopsrequest

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestSequelizeTransactionIDInRow(t *testing.T) {
	const declarations = `export interface Transaction { id: string }
export class Sequelize {
  static useCLS(namespace: object): void;
  transaction(callback: (client: Transaction) => Promise<void>): Promise<void>;
}
export class Model {
  static create(values: object, options?: object): Promise<void>;
  static update(values: object, options?: object): Promise<void>;
  static upsert(values: object, options?: object): Promise<void>;
  static destroy(options: object): Promise<void>;
}`
	const source = `import { Model, Sequelize } from "sequelize";
const database = new Sequelize();
declare function wrap(value: unknown): object;
export async function save() {
  await database.transaction(async client => {
    await Model.create({ transactionId: client.id });
    await Model.update({ transactionId: client.id }, { where: { id: 1 } });
    await Model.upsert({ transactionId: client.id }, { transaction: null });
    await Model.create({ transactionId: client.id }, { transaction: client });
    await Model.create({ client, transactionId: client.id });
    await Model.create({ transactionId: client.id, metadata: { client } });
    await Model.create({ transactionId: wrap(client.id) });
    await Model.create({ transactionId: client.id }, wrap(client));
    await Model.create(wrap(client));
    await Model.create({}, { transaction: undefined });
    await Model.destroy({ where: { id: 1 }, ['transaction']: null });
    await Model.create({}, { transaction: null, ...wrap(1) });
    await Model.create({}, { transaction: null, ...{ transaction: client } });
    await Model.create({}, { transaction: null, ...{ transaction: undefined } });
    await Model.create({ transaction: null });
  });
}`
	for _, test := range []struct {
		startup string
		want    []int
	}{
		{"", []int{6, 7, 8, 15, 16, 19, 20}},
		{"\nSequelize.useCLS({});", []int{8, 16}},
	} {
		project := testprogram.New(t, map[string]string{
			"node_modules/sequelize/index.d.ts": declarations,
			"main.ts":                           source + test.startup,
		})
		project.Engine.FS = clientTestFS{project.FS, project.Engine}
		project.Engine.Scan.FS = project.Engine.FS
		file := project.File(t, "main.ts")
		context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
		var lines []int
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			if report.RuleID == libraryTransactionEscapeRuleID {
				lines = append(lines, tsx.ECMALine(file, report.Node.Pos())+1)
			}
		}
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) {
				CheckLibraryTransactionEscape(node, context)
			}
		}
		if !slices.Equal(lines, test.want) {
			t.Errorf("startup %q: reported lines %v, want %v", test.startup, lines, test.want)
		}
	}
}
