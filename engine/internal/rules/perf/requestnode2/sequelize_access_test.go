package requestnode2

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestSequelizeStaticReadMembers(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/sequelize/package.json": `{"name":"sequelize","types":"index.d.ts"}`,
		"node_modules/sequelize/index.d.ts": `
			export class Model {
				static init(attributes: object, options: object): void;
				static findAll(options?: object): Promise<Model[]>;
				static findByPk(id: string, options?: object): Promise<Model>;
			}
			export const DataTypes: { STRING: string };
			export class Sequelize { define(name: string, attributes: object): typeof Model; }
		`,
		"products.ts": `
			import { Model, DataTypes, Sequelize } from "sequelize";
			class Product extends Model {}
			Product.init({name: DataTypes.STRING}, {modelName: "product"});
			class Label extends Model {}
			Label["init"]({name: DataTypes.STRING}, {modelName: "label"});
			class Custom extends Model { static async findAll() { return []; } }
			Custom.init({name: DataTypes.STRING}, {modelName: "custom"});
			declare const db: Sequelize;
			const Store = db['define']("store", {name: DataTypes.STRING});
			declare const lookup: string;
			declare const local: { findAll(): Promise<Product[]> };
			async function plain() { return await Product.findAll({limit: 10}); }
			async function bracketed() { return await Product['findAll']({limit: 20}); }
			async function primary(id: string) { return await Product['findByPk' as const](id); }
			async function labels() { return await Label.findAll(); }
			async function stores() { return await Store['findAll'](); }
			async function override() { return await Custom['findAll'](); }
			async function raw() { return await Product['findAll']({raw: true}); }
			async function dynamic() { return await Product[lookup](); }
			async function unrelated() { return await local['findAll'](); }
		`,
	})
	file := project.File(t, "products.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	var reports []string
	context.Reporter = func(context *rule.Context, report rule.Report) {
		reports = append(reports, context.NodeText(report.Node))
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			checkSequelizeMissingRaw(node, file, context)
		}
	}
	want := []string{
		"Product.findAll({limit: 10})", "Product['findAll']({limit: 20})", "Product['findByPk' as const](id)",
		"Label.findAll()", "Store['findAll']()",
	}
	if !slices.Equal(reports, want) {
		t.Fatalf("reads missing raw = %v, want %v", reports, want)
	}
}
