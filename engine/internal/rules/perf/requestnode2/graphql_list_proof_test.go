package requestnode2

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

type graphQLProofCase struct {
	file, from, to string
	confirmed      bool
}

func TestGraphQLListReadProof(t *testing.T) {
	const source = `
		import { Resolver, ResolveField, Query, Parent } from "@nestjs/graphql";
		import { PrismaClient } from "./generated/prisma/client";
		class Database extends PrismaClient {}
		class Group { id!: string }
		class Rows {
			constructor(private readonly prisma: Database) {}
			async read(groupId: string): Promise<unknown[]> {
				const rows = await this.prisma.entry.findMany({ where: { groupId } });
				return rows;
			}
		}
		@Resolver(() => Group)
		export class Fields {
			constructor(private readonly rows: Rows) {}
			@Query(() => [Group]) groups() { return listGroups(); }
			@ResolveField(() => [String])
			entries(@Parent() group: Group) { return this.rows.read(group.id); }
		}`
	cases := []graphQLProofCase{
		{"uninstalled.ts", "", "", true},
		{"typed/read.ts", "./generated/prisma/client", "@prisma/client", true},
		{"named.ts", "{ groupId }", "{ ownerId: groupId }", true},
		{"singular.ts", "[Group]", "Group", false},
		{"different.ts", "[Group]", "[Fields]", false},
		{"unrelated.ts", "@nestjs/graphql", "other", false},
		{"fixed.ts", "{ groupId }", "{ groupId: 'fixed' }", false},
		{"overwritten.ts", "{ groupId }", "{ groupId, ...filters }", false},
		{"unique.ts", "findMany", "findUnique", false},
		{"throw.ts", "findMany", "findUniqueOrThrow", false},
		{"cache.ts", "const rows", "if (cached) return cached; const rows", false},
		{"memoized.ts", "async read", "@Cached() async read", false},
		{"missingKey.ts", "group.id", "group.unknown", false},
		{"config.ts", "this.prisma.entry.findMany", "config.get", false},
		{"loader.ts", "this.prisma.entry.findMany", "loader.load", false},
		{"loaderAfterRead.ts", "return rows;", "return loader.load(groupId);", false},
		{"lookalike.ts", "./generated/prisma/client", "./fake", false},
		{"unknown.ts", "prisma.entry", "prisma.missing", false},
	}
	const schema = "model Entry {\n  id String @id\n  groupId String\n}\n"
	files := map[string]string{
		"package.json":         "{}",
		"prisma/schema.prisma": schema,
		"typed/package.json":   "{}",
		"typed/node_modules/@prisma/client/index.d.ts": `
			export interface EntryDelegate { findMany(options: unknown): Promise<unknown[]> }
			export class PrismaClient { entry: EntryDelegate }`,
	}
	for _, sample := range cases {
		files[sample.file] = strings.Replace(source, sample.from, sample.to, 1)
	}
	checkGraphQLListReadCases(t, files, cases)

	// No installed dependency. Only one package declares a matching model.
	direct := strings.NewReplacer(
		"./generated/prisma/client", "@prisma/client",
		"constructor(private readonly prisma: Database) {}", "private readonly prisma = new PrismaClient();",
	).Replace(source)
	checkGraphQLListReadCases(t, map[string]string{
		"with/package.json":         "{}",
		"with/prisma/schema.prisma": schema,
		"with/read.ts":              direct,
		"without/package.json":      "{}",
		"without/read.ts":           direct,
	}, []graphQLProofCase{
		{file: "with/read.ts", confirmed: true},
		{file: "without/read.ts", confirmed: false},
	})
}

func checkGraphQLListReadCases(t *testing.T, files map[string]string, cases []graphQLProofCase) {
	t.Helper()
	project := testprogram.New(t, files, func(options *core.CompilerOptions) { options.ExperimentalDecorators = core.TSTrue })
	for _, sample := range cases {
		file := project.File(t, sample.file)
		field := testprogram.Find(file, func(node *ast.Node) bool {
			return ast.IsMethodDeclaration(node) && node.Name().Text() == "entries"
		})
		for _, proofOnly := range []bool{false, true} {
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
			context.Scan.ProofOnlyRules = map[string]bool{"graphql-n-plus-one-resolver": proofOnly}
			confirmed := 0
			context.Reporter = func(_ *rule.Context, report rule.Report) {
				if report.Details != nil && report.Details.String("confidence") == "confirmed" &&
					report.Details.String("confidenceReason") == evidence.GraphQLListRead && evidence.GraphQLListRead != "" {
					confirmed++
				} else if proofOnly {
					t.Errorf("%s emitted an unconfirmed report in proof-only mode", sample.file)
				}
			}
			checkGraphqlNPlusOneResolver(field, context)
			if (confirmed == 1) != sample.confirmed || confirmed > 1 {
				t.Errorf("%s proofOnly=%t got %d confirmed reports, want confirmed=%t", sample.file, proofOnly, confirmed, sample.confirmed)
			}
		}
	}
}
