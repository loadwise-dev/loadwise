package writes

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
)

func TestDynamicQueryWithTemplateDelimiter(t *testing.T) {
	sourcetest.RunSiteCases(t, "pg-dynamic-query-text", pgDynamicQueryTextFix, []sourcetest.SiteCase{
		{
			Name: "escaped backtick", File: "query.ts", Target: "userId",
			Code: "pool.query(`SELECT '\\`' FROM users\nWHERE id = ${userId}`);",
		},
		{
			Name: "ordinary multiline query", File: "query.ts", Target: "userId",
			Code: "pool.query(`SELECT 'ok' FROM users\nWHERE id = ${userId}`);",
			Want: "pool.query(`SELECT 'ok' FROM users\nWHERE id = $1`, [userId]);",
		},
	})
}

func TestDeletePreflightWithAnArrayHole(t *testing.T) {
	text := "async function remove(id: string) {\n  const [, row] = await db.select().from(items);\n  if (!row) throw new Error('missing');\n  await db.delete(items).where(eq(items.id, id));\n}\n"
	files := sourcetest.NewProject(t, Builders(), map[string]string{"a.ts": text})
	file := sitefix.NewFile("a.ts", filepath.Join(files.Folder, "a.ts"), text, nil)
	statements := file.Source.Statements.Nodes[0].Body().Statements()
	digest := jsv.Member{Key: "mysql2DeletePreflight", Value: preflightDigest(file.Source, statements[0], statements[2])}
	if fix := files.Build(t, "drizzle-write-preflight", "a.ts", "db.select", digest); fix != nil {
		t.Errorf("fix: %+v", fix)
	}
}

const countSchema = "model User {\n  id Int @id\n  posts Post[]\n}\n\nmodel Post {\n  id Int @id\n  authorId Int\n  author User @relation(fields: [authorId], references: [id])\n}\n"

var pagedUsers = jsv.Member{Key: "message", Value: "Paged User.findMany() selects `_count`."}

func TestRelationCountInABatchBoundToAnArrayHole(t *testing.T) {
	text := "async function page() {\n  const [, total] = await prisma.$transaction([\n    prisma.user.findMany({ take: 5, include: { _count: { select: { posts: true } } } }),\n    prisma.user.count(),\n  ]);\n  return total;\n}\n"
	files := sourcetest.NewProject(t, Builders(), map[string]string{"package.json": "{}", "prisma/schema.prisma": countSchema, "a.ts": text})
	if fix := files.Build(t, "prisma-relation-count-in-list", "a.ts", "findMany", pagedUsers); fix != nil {
		t.Errorf("fix: %+v", fix)
	}
}

func TestPrismaSchemaIsReadOncePerRun(t *testing.T) {
	text := "async function page() {\n  return prisma.user.findMany({ take: 5, include: { _count: { select: { posts: true } } } });\n}\n"
	files := sourcetest.NewProject(t, Builders(), map[string]string{"package.json": "{}", "prisma/schema.prisma": countSchema, "a.ts": text})
	build := func() *sitefix.Result {
		return files.Build(t, "prisma-relation-count-in-list", "a.ts", "findMany", pagedUsers)
	}
	if build() == nil {
		t.Fatal("no fix was built")
	}
	if err := os.Remove(filepath.Join(files.Folder, "prisma", "schema.prisma")); err != nil {
		t.Fatal(err)
	}
	if build() == nil {
		t.Error("the schema was read again")
	}
	files.Registry = Builders()
	if build() != nil {
		t.Error("a new run must read the schema again")
	}
}

const insertedID = "import { sql } from 'drizzle-orm';\nexport async function create(tx) {\n  await tx.insert(items).values({ a: 1 });\n  const rows = await tx.execute(sql`SELECT LAST_INSERT_ID() as id`);\n  const id = rows[0][0].id;\n  return id;\n}\n"

func helperFix(t *testing.T, files *sourcetest.Project, name string) []sitefix.Target {
	t.Helper()
	fix := files.Build(t, "drizzle-last-insert-id", name, "tx.execute")
	if fix == nil || len(fix.Targets) != 2 {
		t.Fatalf("fix: %+v", fix)
	}
	return fix.Targets
}

func TestInsertedIDImportFollowsATsconfigWithComments(t *testing.T) {
	files := sourcetest.NewProject(t, Builders(), map[string]string{
		"package.json":    "{}",
		"src/database/.k": "",
		"src/a.ts":        insertedID,
		"tsconfig.json":   "{\n  // Node resolution\n  \"compilerOptions\": { \"module\": \"NodeNext\", \"strict\": true, },\n}\n",
	})
	edited := applied(insertedID, helperFix(t, files, "src/a.ts")[0].Edits)
	if !strings.Contains(edited, "from './database/read-inserted-id.js';") {
		t.Errorf("NodeNext needs the extension:\n%s", edited)
	}
}

func TestTsconfigModuleSettings(t *testing.T) {
	for text, want := range map[string]bool{
		`{"compilerOptions":{"module":"Node16"}}`:                              true,
		`{"compilerOptions":{"module":7,"moduleResolution":"nodenext"}}`:       true,
		`{"compilerOptions":{"Module":"NodeNext"}}`:                            false,
		`{"compilerOptions":{"module":"ESNext","moduleResolution":"Bundler"}}`: false,
		`{"extends":"./base.json"}`:                                            false,
		`[]`:                                                                   false,
		``:                                                                     false,
	} {
		if got := compilerOptionsNeedExtensions(filepath.Join(t.TempDir(), "tsconfig.json"), text); got != want {
			t.Errorf("%s: %v, want %v", text, got, want)
		}
	}
}

// The process may run in another folder than the project it was asked about.
func TestCreatedHelperIsNamedRelativeToTheRunFolder(t *testing.T) {
	files := sourcetest.NewProject(t, Builders(), map[string]string{"package.json": "{}", "src/database/.k": "", "src/users/a.ts": insertedID})
	created := helperFix(t, files, "src/users/a.ts")[1]
	if want := filepath.Join("src", "database", helperFileName); created.File != want {
		t.Errorf("created %s, want %s", created.File, want)
	}
}

func TestInsertedIDIgnoresJSDocTypes(t *testing.T) {
	text := strings.Replace(insertedID, "  const id = rows[0][0].id;\n  return id;", "  /** @type {{ id: number }} */\n  const row = rows[0]?.[0];\n  const value = Number(row?.id ?? 0);\n  return value;", 1)
	text = strings.Replace(text, "rows[0]?.[0]", "rows[0]?.[0]", 1)
	files := sourcetest.NewProject(t, Builders(), map[string]string{"package.json": "{}", "a.js": text})
	plain := strings.Replace(text, "  /** @type {{ id: number }} */\n", "", 1)
	files.Write(t, "plain.js", plain)
	withDoc := files.Build(t, "drizzle-last-insert-id", "a.js", "tx.execute")
	without := files.Build(t, "drizzle-last-insert-id", "plain.js", "tx.execute")
	if without == nil {
		t.Fatal("the lookup without a comment must be fixable")
	}
	if withDoc == nil {
		t.Error("a JSDoc type removed the fix")
	}
}

func TestInsertedIDImportKeepsTheCommentOfTheLastImport(t *testing.T) {
	text := "import a from 'a'; // eslint-disable-line\nrun();\n"
	source := sitefix.NewFile("a.ts", "/a.ts", text, nil).Source
	want := "import a from 'a'; // eslint-disable-line\nimport { readInsertedId } from './b';\nrun();\n"
	if got := applied(text, []sitefix.Edit{importEdit(source, text, "./b")}); got != want {
		t.Errorf("got %q", got)
	}
}
