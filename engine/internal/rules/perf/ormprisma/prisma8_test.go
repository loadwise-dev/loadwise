package ormprisma

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type prisma8FS struct {
	vfs.FS
	program *rule.Program
}

func (files *prisma8FS) LoadwiseProgram() *rule.Program { return files.program }
func (files *prisma8FS) LoadwiseScan() *rule.Scan       { return files.program.Scan }

const prisma8Collections = `
export class CollectionBase {
  where(filter: object): this;
  select(...fields: string[]): this;
  limit(n: number): this;
  offset(n: number): this;
  all(): PromiseLike<any[]> & AsyncIterable<any> & {first(): Promise<any>, toArray(): Promise<any[]>};
  first(filter?: object): Promise<any>;
  updateFirst(input: object): Promise<any>;
}
export interface RuntimeScope { query(plan: unknown): Promise<any[]>; execute(plan: unknown): Promise<void> }
export interface WithBuild { build(): unknown }
export interface PreparedStatement { query(client: RuntimeScope): Promise<any[]> }
export interface PreparedRowQuery { query(client: RuntimeScope): Promise<any[]> }
export interface PreparedExecution { execute(client: RuntimeScope): Promise<void> }
`

func TestPrisma8Queries(t *testing.T) {
	const declarations = `
import { CollectionBase, RuntimeScope, WithBuild } from "@prisma/orm-family-sql";
export interface PostgresQueryMembers extends RuntimeScope {
  orm: {public: {Book: CollectionBase}};
  sql: {public: {Book: WithBuild}};
}
export const db: PostgresQueryMembers;
`
	const calls = `import { db } from "@prisma/orm-postgres";
import { CollectionBase } from "@prisma/orm-family-sql";
class Books extends CollectionBase {}
class Cache extends Books { all() { return [] as any } }
async function load(ids: number[], books: Books, cache: Cache) {
  for (const id of ids) {
    await db.orm.public.Book.first({id});
    await db.orm.public.Book.where({id}).select("id").all();
    await db.orm.public.Book.where({id}).updateFirst({rank: 1});
    const plan = db.sql.public.Book.build();
    await db.query(plan);
    await db.execute(plan);
    db.orm.public.Book.all();
    await cache.all();
    await books.all();
  }
  return Promise.all(ids.map(id => db.orm.public.Book.where({id}).all()));
}
async function use() {
  const count = (await db.orm.public.Book.where({}).all()).length;
  const first = (await db.orm.public.Book.all())[0];
  const slow = await db.orm.public.Book.all().first();
  const filtered = (await db.orm.public.Book.all()).filter(row => row.id === 1);
  const page = (await db.orm.public.Book.limit(2).all()).length;
  const limited = db.orm.public.Book.limit(2);
  const fromPage = (await limited.where({}).all())[0];
  const slice = (await db.orm.public.Book.offset(2).all()).length;
  const absent = (await db.orm.public.Book.select("title").all()).filter(row => row.id === 1);
  const cached = (await new Cache().all()).length;
}`
	reports := prisma8Reports(t, map[string]string{
		"node_modules/@prisma/orm-postgres/index.d.ts": declarations,
		"main.ts": calls,
	})
	want := []string{
		"query-in-loop", "query-in-loop", "query-in-loop", "query-in-loop",
		"query-in-loop", "query-in-loop", "query-in-loop",
		"count-materialization", "first-materialization", "first-materialization", "filter-materialization",
	}
	if !slices.Equal(reports, want) {
		t.Fatalf("got %v, want %v", reports, want)
	}
}

func TestPrisma8Execution(t *testing.T) {
	const prelude = `import { CollectionBase, RuntimeScope, PreparedStatement, PreparedExecution, PreparedRowQuery } from "@prisma/orm-family-sql";
import { CollectionBase as Memory } from "local-cache";
declare const db: RuntimeScope & {orm: {Post: CollectionBase}};
declare const prepared: PreparedStatement, write: PreparedExecution, cache: Memory;
declare const byRow: PreparedRowQuery;
async function run(ids: number[]) {
  for (const id of ids) {
    const posts = db.orm.Post.where({id});
`
	for _, statement := range []string{
		"for await (const post of posts.all()) { console.log(post) }",
		"posts.all().toArray();",
		"const rows = posts.all(); await rows;",
		"await prepared.query(db);",
		"await byRow.query(db);",
		"await write.execute(db);",
	} {
		reports := prisma8Reports(t, map[string]string{"main.ts": prelude + statement + " } }"})
		if !slices.Equal(reports, []string{"query-in-loop"}) {
			t.Errorf("%s: got %v", statement, reports)
		}
	}
	reports := prisma8Reports(t, map[string]string{
		"main.ts": prelude + `
    const unconsumed = posts.all();
    prepared.query(db);
    await cache.all();
  }
  ids.map(id => db.orm.Post.where({id}).all());
}`,
	})
	if len(reports) != 0 {
		t.Errorf("unexpected loop reports: %v", reports)
	}
}

func prisma8Reports(t *testing.T, files map[string]string) []string {
	t.Helper()
	files["node_modules/@prisma/orm-family-sql/index.d.ts"] = prisma8Collections
	files["node_modules/local-cache/index.d.ts"] = prisma8Collections
	project := testprogram.New(t, files)
	source := project.File(t, "main.ts")
	project.Engine.FS = &prisma8FS{project.FS, project.Engine}
	project.Engine.Scan.FS = project.Engine.FS
	context := rule.NewContext(project.Engine.Scan, project.Engine, source, "performance")
	var reports []string
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		if report.Details == nil {
			t.Fatal("missing Prisma 8 details")
		}
		if version, _ := report.Details.Get("prismaVersion"); version != 8 {
			t.Errorf("missing Prisma 8 marker for %s", report.RuleID)
		}
		reports = append(reports, strings.TrimPrefix(report.RuleID, "prisma-"))
		if strings.Contains(report.Message, "findMany") {
			t.Errorf("Prisma 7 advice for Prisma 8: %s", report.Message)
		}
	}
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			CheckPrismaCall(node, context)
		}
		tsx.ForEachChild(node, visit)
	}
	visit(source.AsNode())
	return reports
}
