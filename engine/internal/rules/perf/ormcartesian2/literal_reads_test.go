package ormcartesian2

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestLiteralReadProof(t *testing.T) {
	const client = `export interface UserDelegate { findMany(options?: object): Promise<object[]>; count(): Promise<number>; create(options: object): Promise<object> }`
	const prelude = `import type {UserDelegate} from "@prisma/client";
		declare const db: { user: UserDelegate; $transaction(run: (tx: any) => unknown): unknown };
		declare function remote(): Promise<number>;
		const total = () => db.user.count();
		function forward() { return (total()); }
		const stored = () => { const pending = db.user.count(); return pending; };
		const consumed = async () => { const pending = total(); return await pending; };
		const awaitedLocal = async () => { const pending = db.user.count(); const count = await pending; return count; };
		const joinedLocal = () => { const pending = db.user.count(); return Promise.all([pending]); };
		const joinedCall = async () => { await Promise.all([db.user.count()]); return 1; };
		const detachedCall = async () => { Promise.all([db.user.count()]); return 0; };
		const detachedLocal = async () => { const pending = db.user.count(); Promise.all([pending]); return 0; };
		const shadowed = async () => {
			const pending = db.user.count();
			{ const pending = Promise.resolve(0); await pending; }
			return 0;
		};
		const nestedWait = async () => { const pending = db.user.count(); return async () => await pending; };
		const unreachable = async () => { const pending = db.user.count(); return 0; await pending; };
		async function maybe(enabled = false) {
			if (enabled) return db.user.count();
			return 0;
		}
		const alternate = async (enabled = false) => {
			if (!enabled) { return 0; } else { return await total(); }
		};
		const either = async (enabled = false) => {
			if (enabled) return db.user.count();
			else return db.user.findMany();
		};
		const gated = async (enabled = false) => {
			const pending = db.user.count();
			if (!enabled) return 0;
			return pending;
		};
		const enabledByDefault = async (enabled = true) => {
			const pending = db.user.count();
			if (!enabled) { return 0; }
			return await pending;
		};
		const skipCount = async (skip: boolean) => {
			const pending = db.user.count();
			if (skip) return 0;
			return pending;
		};
		declare const options: { first?: number; second?: number } | undefined;
		const discarded = async () => { db.user.count(); return 0; };
		const unused = async () => { const pending = db.user.count(); return 0; };
		const dropped = async () => { forward(); return 0; };
		const closure = async () => async () => db.user.count();
		const byGroup = (group: number) => async (id?: number) => {
			if (!id) return;
			const result = await db.user.count();
			return result;
		};
		const nestedWrite = (group: number) => async () => { await db.user.create({ group }); return db.user.count(); };
		const factoryEffect = (group = remote()) => async () => db.user.count();
		function* generator() { return db.user.count(); }
		const make = async () => { await db.user.create({}); return db.user.count(); };
		declare const outer: number[];
		declare const loose: any;
		const shaped = async () => { const rows: any = await db.user.findMany(); return rows.map(Number); };
		const guessed = async () => { const rows: any = loose; await db.user.count(); return rows.map(Number); };
		declare function fetched(): Promise<number>;
		let hits = 0;
		const unknown = async () => { await db.user.count(); return fetched(); };
		const three = async () => { await db.user.create({}); };
		const two = () => three();
		const one = () => two();
		const deepWrite = async () => { await one(); return db.user.count(); };
		const counted = async () => { hits++; return db.user.count(); };
		const collected = async () => { outer.push(await db.user.count()); };
		const locally = async () => { const rows: number[] = []; rows.push(await db.user.count()); return rows.map(Number); };
		const onClient = (client: typeof db) => client.user.count();
		`
	for _, sample := range []struct {
		name, body string
		confirmed  bool
	}{
		{"direct reads", "return [await db.user.count(), await db.user.findMany()]", true},
		{"later clock", "return [await db.user.count(), await db.user.findMany({since: Date.now()})]", false},
		{"later new Date", "return {total: await db.user.count(), rows: await db.user.findMany({since: new Date()})}", false},
		{"empty Date spread", "const args: [] = []; return [await db.user.count(), await db.user.findMany({since: new Date(...args)})]", false},
		{"later Date as function", "return [await db.user.count(), await db.user.findMany({day: Date()})]", false},
		{"later clock alias", "const now = Date.now; return [await db.user.count(), await db.user.findMany({since: now()})]", false},
		{"helper clock initializer", "const recent = () => { const since = new Date(); return db.user.findMany({since}); }; return [await total(), await recent()]", false},
		{"first clock", "return [await db.user.findMany({since: Date.now()}), await db.user.count()]", true},
		{"precomputed time", "const since = Date.now(); return [await db.user.count(), await db.user.findMany({since})]", true},
		{"fixed Date", "return [await db.user.count(), await db.user.findMany({since: new Date(0)})]", true},
		{"parsed date", "return [await db.user.count(), await db.user.findMany({since: Date.parse('2025-01-01')})]", true},
		{"UTC date", "return [await db.user.count(), await db.user.findMany({since: Date.UTC(2025, 0, 1)})]", true},
		{"helper reads", "return {a: await total(), b: await db.user.count()}", true},
		{"forwarded synchronous return", "return [await forward(), await db.user.count()]", true},
		{"returned query binding", "return [await stored(), await db.user.count()]", true},
		{"awaited forwarded binding", "return [await consumed(), await db.user.count()]", true},
		{"awaited local initializer", "return [await awaitedLocal(), await db.user.count()]", true},
		{"returned joined binding", "return [await joinedLocal(), await db.user.count()]", true},
		{"awaited join", "return [await joinedCall(), await db.user.count()]", true},
		{"detached join", "return [await detachedCall(), await db.user.count()]", false},
		{"detached join of binding", "return [await detachedLocal(), await db.user.count()]", false},
		{"shadowed wait", "return [await shadowed(), await db.user.count()]", false},
		{"wait inside returned closure", "return [await nestedWait(), await db.user.count()]", false},
		{"unreachable wait", "return [await unreachable(), await db.user.count()]", false},
		{"discarded query", "return [await discarded(), await db.user.count()]", false},
		{"unused query binding", "return [await unused(), await db.user.count()]", false},
		{"discarded synchronous forwarder", "return [await dropped(), await db.user.count()]", false},
		{"returned closure", "return [await closure(), await db.user.count()]", false},
		{"immediately invoked reader", "return {first: await byGroup(1)(2), second: await byGroup(1)(3)}", true},
		{"missing inner argument", "return [await byGroup(1)(), await byGroup(1)()]", false},
		{"falsy inner argument", "return [await byGroup(1)(0), await byGroup(1)(2)]", false},
		{"dynamic optional ids", "return {first: await byGroup(1)(options?.first), second: await byGroup(1)(options?.second)}", true},
		{"default skips lazy query", "return [await gated(), await db.user.count()]", false},
		{"default skips then read", "return [await maybe(), await db.user.count()]", false},
		{"undefined skips then read", "return [await maybe(undefined), await db.user.count()]", false},
		{"override admits then read", "return [await maybe(true), await db.user.count()]", true},
		{"default skips else helper", "return [await alternate(), await db.user.count()]", false},
		{"override admits else helper", "return [await alternate(true), await db.user.count()]", true},
		{"other arm still reads", "return [await either(), await db.user.count()]", true},
		{"explicit value overrides false default", "return [await gated(true), await db.user.count()]", true},
		{"explicit false overrides true default", "return [await enabledByDefault(false), await db.user.count()]", false},
		{"undefined uses true default", "return [await enabledByDefault(undefined), await db.user.count()]", true},
		{"positive guard skips lazy query", "return [await skipCount(true), await db.user.count()]", false},
		{"positive guard admits lazy query", "return [await skipCount(false), await db.user.count()]", true},
		{"factory only", "return [await byGroup(1), await db.user.count()]", false},
		{"immediately invoked writer", "return [await nestedWrite(1)(), await db.user.count()]", false},
		{"default argument has effects", "return [await factoryEffect()(), await db.user.count()]", false},
		{"unstarted generator", "return [await generator(), await db.user.count()]", false},
		{"unknown work", "return [await remote(), await db.user.count()]", false},
		{"helper writes", "return [await make(), await db.user.count()]", false},
		{"write", "return [await db.user.create({}), await db.user.count()]", false},
		{"caller connection", "return [await db.user.count(), await db.user.findMany(tx)]", false},
		{"transaction", "return db.$transaction(async (client) => [await db.user.count(), await db.user.count()])", false},
		{"helper then unknown", "return [await unknown(), await db.user.count()]", false},
		{"write beyond the followed depth", "return [await deepWrite(), await db.user.count()]", false},
		{"outer counter", "return [await counted(), await db.user.count()]", false},
		{"outer array", "return [await collected(), await db.user.count()]", false},
		{"local array", "return [await locally(), await db.user.count()]", true},
		{"rows of a list read", "return [await shaped(), await db.user.count()]", true},
		{"method of an unknown value", "return [await guessed(), await db.user.count()]", false},
		{"nested in a transaction", "return db.$transaction(async (client) => Promise.all([1].map(async () => [await db.user.count(), await db.user.count()])))", false},
		{"client parameter", "return [await onClient(db), await db.user.count()]", false},
		{"parameter receiver", "return ((own: typeof db) => async () => [await own.user.count(), await own.user.count()])(db)", false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"node_modules/@prisma/client/index.d.ts": client,
				"main.ts":                                prelude + "export async function run(tx: any) { " + sample.body + " }",
			})
			main := project.File(t, "main.ts")
			for _, proofOnly := range []bool{false, true} {
				scan := project.Engine.Scan
				scan.ProofOnlyRules = map[string]bool{literalAwaitsRuleID: proofOnly}
				context := rule.NewContext(scan, project.Engine, main, "perf")
				var got []bool
				context.Reporter = func(_ *rule.Context, report rule.Report) {
					got = append(got, report.Details != nil && report.Details.String("confidenceReason") == evidence.IndependentReads)
				}
				tsx.ForEachDescendant(main.AsNode(), func(node *ast.Node) {
					if ast.IsCallExpression(node) {
						LiteralAwaitsCheck(context, node)
					}
				})
				if !slices.Equal(got, []bool{sample.confirmed}) {
					t.Errorf("proofOnly=%v got %v, want %v", proofOnly, got, sample.confirmed)
				}
			}
		})
	}
}

func TestInheritedTypeormCountProof(t *testing.T) {
	const client = `
		export class EntityManager {}
		export class DataSource { manager: EntityManager }
		export class QueryRunner { manager: EntityManager }
		export class Repository<T> {
			constructor(target: unknown, manager: EntityManager, runner?: QueryRunner);
			count(options: object): Promise<number>;
		}`
	const base = `import {Repository, EntityManager, QueryRunner} from "@n8n/typeorm";
		export abstract class BaseRepository<T> extends Repository<T> {
			constructor(target: unknown, manager: EntityManager, private readonly runner: QueryRunner) {
				super(target, manager);
			}
		}`
	const main = `import {DataSource, QueryRunner} from "@n8n/typeorm";
		import {BaseRepository} from "./base";
		export class Projects extends BaseRepository<object> {
			constructor(source: DataSource, private readonly txRunner: QueryRunner) {
				super("Project", source.manager, txRunner);
			}
			async totals() {
				return {personal: await this.count({where: {type: "personal"}}),
					team: await this.count({where: {type: "team"}})};
			}
		}`
	const override = `count(options: object) { return Promise.resolve(1); }`
	for _, sample := range []struct {
		name, base, main string
		want             bool
	}{
		{"shared data source", base, main, true},
		{"ordinary typeorm", strings.ReplaceAll(base, "@n8n/typeorm", "typeorm"), strings.ReplaceAll(main, "@n8n/typeorm", "typeorm"), true},
		{"base override", strings.Replace(base, "constructor(", override+" constructor(", 1), main, false},
		{"local override", base, strings.Replace(main, "async totals", override+" async totals", 1), false},
		{"rebound count", base, strings.Replace(main, "return {personal:", "this.count = async () => 1; return {personal:", 1), false},
		{"extra base", base, strings.Replace(main, "export class Projects extends BaseRepository<object>", "class More extends BaseRepository<object> {} export class Projects extends More", 1), false},
		{"query runner parameter", base, strings.Replace(main, "source: DataSource", "source: QueryRunner", 1), false},
		{"transaction forwarded", strings.Replace(base, "super(target, manager)", "super(target, runner.manager)", 1), main, false},
		{"bound runner", strings.Replace(base, "super(target, manager)", "super(target, manager, runner)", 1), main, false},
		{"unrelated package", strings.ReplaceAll(base, "@n8n/typeorm", "fake-typeorm"), strings.ReplaceAll(main, "@n8n/typeorm", "fake-typeorm"), false},
		{"renamed fake export", strings.Replace(base, "{Repository,", "{QueryRunner as Repository,", 1), main, false},
		{"unresolved parent", base, strings.Replace(main, "./base", "./missing", 1), false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			project := testprogram.New(t, map[string]string{
				"node_modules/@n8n/typeorm/index.d.ts": client,
				"node_modules/typeorm/index.d.ts":      client,
				"node_modules/fake-typeorm/index.d.ts": client,
				"base.ts":                              sample.base,
				"main.ts":                              sample.main,
			})
			file := project.File(t, "main.ts")
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
			var confirmed []bool
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				confirmed = append(confirmed, report.Details != nil && report.Details.String("confidenceReason") == evidence.IndependentReads)
			}
			tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
				if ast.IsCallExpression(node) {
					LiteralAwaitsCheck(context, node)
				}
			})
			if !slices.Equal(confirmed, []bool{sample.want}) {
				t.Errorf("confirmation = %v, want [%t]", confirmed, sample.want)
			}
		})
	}
}

func TestPrismaWholeColumnDistinctProof(t *testing.T) {
	const schema = `datasource db {
  provider = "postgresql"
}
enum Kind {
  FREE
  PAID
}
model User {
  id Int @id
  kind Kind
  provider String
  email String @unique
  ownerId Int
  @@unique([kind, ownerId])
  @@unique([provider, ownerId])
}`
	const source = `import type {UserDelegate} from "@prisma/client";
		declare const users: UserDelegate;
		async function read() {
			await Promise.all([
				users.findMany({select: {kind: true}, distinct: ["kind"]}),
				users.findMany({distinct: "provider", select: {provider: true}}),
			]);
			users.findMany({select: {kind: true}, distinct: ["kind"]});
			await users.findMany({select: {email: true}, distinct: ["email"]});
			await users.findMany({select: {kind: true}, distinct: ["kind"], where: {ownerId: 1}});
			await users.findMany({select: {kind: true}, distinct: ["kind"], orderBy: {kind: "asc"}});
			await users.findMany({select: {kind: true, id: true}, distinct: ["kind"]});
			await users.findMany({select: {provider: true}, distinct: ["kind"]});
			await users.findMany({...{select: {kind: true}, where: {ownerId: 1}}, distinct: ["kind"]});
			await users.findMany({select: {...{kind: true, id: true}}, distinct: ["kind"]});
		}`
	files := map[string]string{
		"package.json":                           "{}",
		"app/package.json":                       "{}",
		"app/prisma/schema.prisma":               schema,
		"node_modules/@prisma/client/index.d.ts": `export interface UserDelegate { findMany(options: object): Promise<object[]> }`,
		"app/main.ts":                            source,
	}
	project := testprogram.New(t, files)
	reasons := prismaAggregateReasons(project, project.File(t, "app/main.ts"))
	want := make([]string, strings.Count(source, "users.findMany"))
	want[0], want[1] = evidence.UnboundedDistinctPage, evidence.UnboundedDistinctPage
	if !slices.Equal(reasons, want) {
		t.Errorf("expected only the first two queries to be confirmed, got %q", reasons)
	}
	files["prisma/schema.prisma"] = `generator client {
  provider = "prisma-client-js"
  previewFeatures = ["nativeDistinct"]
}
` + schema
	shared := testprogram.New(t, files)
	if got := prismaAggregateReasons(shared, shared.File(t, "app/main.ts")); len(got) != 0 {
		t.Errorf("shared client enables nativeDistinct, got %q", got)
	}
}

func prismaAggregateReasons(project *testprogram.Project, main *ast.SourceFile) []string {
	context := rule.NewContext(project.Engine.Scan, project.Engine, main, "perf")
	var reasons []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		reason := ""
		if report.Details != nil {
			reason = report.Details.String("confidenceReason")
		}
		reasons = append(reasons, reason)
	}
	tsx.ForEachDescendant(main.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			PrismaAggregatesCheck(context, node)
		}
	})
	return reasons
}

func TestPrismaPageProofs(t *testing.T) {
	const client = `export interface UserDelegate { findMany(options: object): Promise<object[]> }`
	const ownSchema, sharedSchema = "app/prisma/schema.prisma", "prisma/schema.prisma"
	const schema = "model User {\n  id Int @id\n  city String\n}\n"
	const nativeDistinct = "generator client {\n  provider = \"prisma-client-js\"\n  previewFeatures = [\"nativeDistinct\"]\n}\n"
	for _, sample := range []struct {
		options, schema string
		want            []string
		schemaFile      string
	}{
		{`distinct: "city"`, schema, []string{""}, ownSchema},
		{`distinct: "city", take: 5`, schema, []string{evidence.UnboundedDistinctPage}, ownSchema},
		{`distinct: "city", take: 5`, nativeDistinct + schema, nil, ownSchema},
		{`distinct: "city", take: 5`, "", []string{""}, ownSchema},
		{`distinct: "city", take: 5`, schema, []string{evidence.UnboundedDistinctPage}, sharedSchema},
		{`distinct: "city", take: 5`, nativeDistinct + schema, nil, sharedSchema},
		{`take: 5, include: {_count: true}`, "", []string{evidence.PagedRelationCount}, ownSchema},
		{`take: 1, include: {_count: true}`, "", []string{""}, ownSchema},
		{`take: -1, include: {_count: true}`, "", []string{""}, ownSchema},
		{`take: -(1 as const), include: {_count: true}`, "", []string{""}, ownSchema},
		{`take: +(1 as const), select: {_count: true}`, "", []string{""}, ownSchema},
		{`take: -(1), select: {_count: true}`, "", []string{""}, ownSchema},
		{`take: -(2 as const), include: {_count: true}`, "", []string{evidence.PagedRelationCount}, ownSchema},
		{`take: -(Math.ceil(Math.random() * 10) as number), include: {_count: true}`, "", []string{evidence.PagedRelationCount}, ownSchema},
		{`take: -2, include: {_count: true}`, "", []string{evidence.PagedRelationCount}, ownSchema},
	} {
		files := map[string]string{
			"package.json":                           "{}",
			"app/package.json":                       "{}",
			"node_modules/@prisma/client/index.d.ts": client,
			"app/main.ts":                            `import type {UserDelegate} from "@prisma/client"; declare const users: UserDelegate; users.findMany({` + sample.options + "})",
		}
		if sample.schema != "" {
			files[sample.schemaFile] = sample.schema
		}
		project := testprogram.New(t, files)
		got := prismaAggregateReasons(project, project.File(t, "app/main.ts"))
		if !slices.Equal(got, sample.want) {
			t.Errorf("%s with schema %q: got %q, want %q", sample.options, sample.schema, got, sample.want)
		}
	}
}
