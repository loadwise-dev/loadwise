package requestnode2

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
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

func TestSequelizeConfirmsOnlyHandlerReads(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/express/package.json": `{"name":"express","types":"index.d.ts"}`,
		"node_modules/express/index.d.ts": `
			export interface Request { query: object }
			export interface Response { json(value: object): void }
		`,
		"node_modules/sequelize/package.json": `{"name":"sequelize","types":"index.d.ts"}`,
		"node_modules/sequelize/index.d.ts": `
			export class Model {
				static init(attributes: object, options: object): void;
				static findAll(options?: object): Promise<Model[]>;
				static findByPk(id: number): Promise<Model>;
			}
			export const DataTypes: { STRING: string };
		`,
		"routes.ts": `
			import { Model, DataTypes } from "sequelize";
			import { type Request as Inbound, type Response as Outbound } from "express";
			class Address extends Model {}
			Address.init({name: DataTypes.STRING}, {modelName: "address"});
			export function list() {
				return async (req: any, res: any) => { res.json(await Address.findAll({limit: 1})); };
			}
			export async function repository() { return await Address.findAll({limit: 2}); }
			export const detail = async ({query}: Inbound, res: Outbound) => {
				const address = await Address.findByPk(1);
				res.json({address});
			};
			export const untyped = async ({query}: any, res: any) => {
				const address = await Address.findByPk(2);
				res.json({address});
			};
			export const helper = async ({query}: Inbound, res: Outbound) => {
				return await Address.findByPk(3);
			};
			export const shadowed = async ({query}: Inbound, res: Outbound) => {
				const address = await Address.findByPk(4);
				{
					const res = { json(value: object) {} };
					res.json({address});
				}
			};
		`,
	})
	file := project.File(t, "routes.ts")
	for _, example := range []struct {
		onlyProof bool
		want      []bool
	}{{false, []bool{true, false, true, false, false, false}}, {true, []bool{true, true}}} {
		scan := project.Engine.Scan
		scan.ProofOnlyRules = map[string]bool{sequelizeRawRuleID: example.onlyProof}
		context := rule.NewContext(scan, project.Engine, file, "performance")
		var confirmed []bool
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			confirmed = append(confirmed, report.Details != nil && report.Details.String("confidenceReason") == evidence.UnneededInstances)
		}
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) {
				checkSequelizeMissingRaw(node, file, context)
			}
		}
		if !slices.Equal(confirmed, example.want) {
			t.Errorf("onlyProof=%v confirmed = %v, want %v", example.onlyProof, confirmed, example.want)
		}
	}
}
