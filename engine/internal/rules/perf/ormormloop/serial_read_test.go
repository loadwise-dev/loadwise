package ormormloop

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestSerialORMRead(t *testing.T) {
	const repository = `
		import { Repository, Any, In } from 'typeorm';
		type Row = {id: string, ownerId: string};
		class Service {
			constructor(private readonly items: Repository<Row>, private readonly owners: Repository<Row>) {}
			async list(ids: string[], tenantId: string, other: Row) {
				const rows = await this.items.find({select: ['id', 'ownerId'], where: {id: Any(ids), tenantId}});
				for (const row of rows) {
					const owner = await this.owners.findOne({where: {id: row.ownerId, tenantId}});
					if (!owner) continue;
				}
			}
		}`
	const model = `
		import { Model } from 'sequelize';
		class File extends Model {}
		type Row = {id: string, tenantId: string};
		async function load(rows: Row[]) {
			for (const row of rows) {
				const ids = (await File.findAll({attributes: ['id'], where: {tenantId: row.tenantId, parentId: row.id}})).map(file => file.id);
			}
		}`
	const fanout = `
		import { Model } from 'sequelize';
		class Account extends Model {}
		type Row = {ownerId: string};
		declare const other: Row;
		declare const transaction: object;
		declare function load(row: Row): Promise<string>;
		declare function batches(fn: (rows: Row[]) => Promise<void>): void;
		batches(async (rows) => {
			for (const row of rows) {
				const [item, user] = await Promise.all([load(row), Account.findByPk(row.ownerId)]);
			}
		});`
	groupUsers := strings.NewReplacer("type Row = {ownerId: string};", "class GroupUser { userId!: string; }",
		"Row", "GroupUser", "ownerId", "userId").Replace(fanout)
	const grouped = `
		import type { Database } from '@strapi/database';
		type Row = {owner_id: number, table: string};
		async function load(db: Database, model: {table: string}, groups: Record<string, Row[]>, other: Row) {
			for (const [, rows] of Object.entries(groups)) {
				if (rows.length <= 1) { continue; }
				for (const row of rows) {
					const account = await db.connection(model.table).select('name').where('id', row.owner_id).first();
				}
			}
		}`
	const knex = `
		import type { Knex } from 'knex';
		async function load(db: Knex, rows: { ownerId: number }[]) {
			for (const row of rows) {
				const account = await db('users').select('name').where('id', row.ownerId).first();
			}
		}`
	cases := []struct {
		file, source, before, after string
		want                        bool
	}{
		{"any.ts", repository, "", "", true},
		{"in.ts", repository, "Any(ids)", "In(ids)", true},
		{"one.ts", repository, "Any(ids)", "ids[0]", false},
		{"tuple.ts", repository, "ids: string[]", "ids: [string, string]", false},
		{"page.ts", repository, "select:", "take: 2, select:", false},
		{"limited.ts", repository, "for (const row", "rows.length = 1; for (const row", false},
		{"unrelated.ts", repository, "row.ownerId", "other.ownerId", false},
		{"cache.ts", repository, "findOne({", "findOne({cache: true,", false},
		{"override.ts", repository, "row.ownerId, tenantId", "row.ownerId, ...other", false},
		{"children.ts", model, "", "", true},
		{"fanout.ts", fanout, "", "", true},
		{"group-user.ts", groupUsers, "", "", true},
		{"null-key.ts", fanout, "ownerId: string", "ownerId: null", false},
		{"nullable-key.ts", fanout, "ownerId: string", "ownerId: string | null", false},
		{"optional-key.ts", fanout, "ownerId: string", "ownerId?: string", false},
		{"unknown-key.ts", fanout, "ownerId: string", "ownerId: any", false},
		{"inherited.ts", fanout, "class Account extends Model {}", "class RecordBase extends Model {} class Account extends RecordBase {}", true},
		{"callback-row.ts", fanout, "(rows) =>", "(rows: Row[]) =>", true},
		{"unverified.ts", fanout, "from 'sequelize'", "from './models'", false},
		{"source-model.ts", fanout, "from 'sequelize'", "from 'sequelize-typescript'", true},
		{"shadowed-promise.ts", fanout, "declare const other: Row;", "declare const Promise: PromiseConstructor;", false},
		{"race.ts", fanout, "Promise.all", "Promise.race", false},
		{"unawaited.ts", fanout, "const [item, user] = await", "void", false},
		{"mapped.ts", fanout, "[load(row), Account.findByPk(row.ownerId)]", "rows.map(item => Account.findByPk(item.ownerId))", false},
		{"constant-key.ts", fanout, "row.ownerId", "other.ownerId", false},
		{"singleton.ts", fanout, "for (const row", "if (rows.length > 1) return; for (const row", false},
		{"exactly-one.ts", fanout, "for (const row", "if (rows.length !== 1) return; for (const row", false},
		{"loose-singleton.ts", fanout, "for (const row", "if (rows.length != 1) return; for (const row", false},
		{"exactly-two.ts", fanout, "for (const row", "if (rows.length !== 2) return; for (const row", true},
		{"skip-one.ts", fanout, "for (const row", "if (rows.length === 1) return; for (const row", true},
		{"fixed-tuple.ts", fanout, "rows: Row[]", "rows: [Row]", false},
		{"options.ts", fanout, "row.ownerId", "row.ownerId, {transaction}", false},
		{"primary-override.ts", fanout, "extends Model {}", "extends Model { static async findByPk(id: string) { return null; } }", false},
		{"alias-override.ts", fanout, "type Row", "const Local = Account; Local.findByPk = async () => null; type Row", false},
		{"other-alias.ts", fanout, "type Row", "class Other extends Model {} const Local = Other; Local.findByPk = async () => null; type Row", true},
		{"delegate-override.ts", fanout, "extends Model {}", "extends Model { static async findOne() { return null; } }", false},
		{"small.ts", model, "rows: Row[]", "rows: [Row]", false},
		{"lock.ts", model, "attributes:", "lock: true, attributes:", false},
		{"knex.ts", knex, "", "", true},
		{"knex-single.ts", knex, "for (const row", "if (rows.length > 1) return; for (const row", false},
		{"knex-max-one.ts", knex, "for (const row", "if (rows.length >= 2) { throw new Error(); } for (const row", false},
		{"knex-empty.ts", knex, "for (const row", "if (rows.length === 0) return; for (const row", true},
		{"knex-observe.ts", knex, "for (const row", "if (rows.length > 1) console.log(rows.length); for (const row", true},
		{"knex-group.ts", grouped, "", "", true},
		{"knex-singleton.ts", grouped, "rows.length <= 1", "rows.length > 1", false},
		{"knex-truncate.ts", grouped, "for (const row of", "rows.length = 1; for (const row of", false},
		{"knex-alias.ts", grouped, "for (const row of", "const alias = rows; alias.length = 1; for (const row of", false},
		{"knex-copy.ts", grouped, "for (const row of", "const copy = rows.slice(); copy.length = 1; for (const row of", true},
		{"knex-other.ts", grouped, "row.owner_id", "other.owner_id", false},
		{"knex-shadows.ts", grouped, "const account", "const row = other; const account", false},
		{"knex-table.ts", grouped, "model.table", "row.table", false},
		{"knex-lazy.ts", grouped, "await db", "db", false},
		{"knex-batch.ts", grouped, "where('id', row.owner_id)", "whereIn('id', [row.owner_id])", false},
		{"knex-lock.ts", grouped, ".first()", ".forUpdate().first()", false},
		{"knex-unknown.ts", grouped, "@strapi/database", "local", false},
		{"knex-write.ts", grouped, ".select('name')", ".update({name:'updated'})", false},
	}
	files := map[string]string{
		"node_modules/knex/index.d.ts": `
			export interface Knex { (table: string): QueryBuilder }
			export interface QueryBuilder { select(column: string): QueryBuilder; where(column: string, id: number): QueryBuilder; first(): Promise<unknown> }`,
		"node_modules/typeorm/index.d.ts": `
			export class Repository<T> { find(options: object): Promise<T[]>; findOne(options: object): Promise<T | null> }
			export function Any(ids: string[]): unknown;
			export function In(ids: string[]): unknown;`,
		"node_modules/sequelize/index.d.ts": `export class Model {
			static findAll(options: object): Promise<{id: string}[]>;
			static findByPk(id: string, options?: object): Promise<Model | null>;
		}`,
	}
	for _, test := range cases {
		files[test.file] = strings.Replace(test.source, test.before, test.after, 1)
	}
	project := testprogram.New(t, files)
	for _, test := range cases {
		t.Run(test.file, func(t *testing.T) {
			file := project.File(t, test.file)
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
			confirmed := false
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				if report.RuleID == "orm-query-in-loop" && report.Details != nil &&
					report.Details.String("confidence") == "confirmed" && report.Details.String("confidenceReason") == evidence.SerialORMRead {
					confirmed = true
				}
			}
			tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
				if ast.IsCallExpression(node) {
					CheckOrmQuery(node, context)
				}
			})
			if confirmed != test.want {
				t.Fatalf("confirmed = %t, want %t", confirmed, test.want)
			}
		})
	}
}
