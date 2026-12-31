package ormcartesian2

import (
	"slices"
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
		{"helper reads", "return {a: await total(), b: await db.user.count()}", true},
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
		main := project.File(t, "app/main.ts")
		context := rule.NewContext(project.Engine.Scan, project.Engine, main, "perf")
		var got []string
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			reason := ""
			if report.Details != nil {
				reason = report.Details.String("confidenceReason")
			}
			got = append(got, reason)
		}
		tsx.ForEachDescendant(main.AsNode(), func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				PrismaAggregatesCheck(context, node)
			}
		})
		if !slices.Equal(got, sample.want) {
			t.Errorf("%s with schema %q: got %q, want %q", sample.options, sample.schema, got, sample.want)
		}
	}
}
