package ormprisma

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

const contractText = `// use prisma-8
capabilities {
  +postgres18
  +postgresDriver
}
model Post {
  id Int @id
  authorId Int
  author User @relation(fields: [authorId], references: [id])
  @@index([id], map: "by_id")
}
model User {
  id Int @id
}`

func TestPrisma8RelationIndexes(t *testing.T) {
	for _, test := range []struct {
		name, relation, explicit string
		indexes, missing         int
	}{
		{"default", "", "", 3, 0},
		{"opt out", ", index: false", "", 2, 1},
		{"replacement", "", "@@index([authorId])", 3, 0},
		{"unique", "", "@@unique([authorId])", 3, 0},
		{"ordered", "", "@@index([sort(authorId, Desc)])", 3, 0},
		{"partial", "", "@@index([authorId], where: sql`active`)", 4, 0},
		{"longer", "", "@@index([authorId, id])", 4, 0},
		{"named backing", ", index: \"by_author\"", "@@index([authorId, id], name: \"by_author\")", 3, 0},
		{"disabled constraint", ", constraint: false, index: false", "", 2, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := strings.Replace(contractText, "[id])", "[id]"+test.relation+")", 1)
			source = strings.Replace(source, "@@index", test.explicit+"\n  @@index", 1)
			files := schemaProject(map[string]string{
				"prisma.config.ts": "export default definePrismaConfig({ orm: ormConfig({ contract: './db/blog.prisma' }) })",
				"db/blog.prisma":   source,
			})
			context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
			schema := LoadPrismaSchema(files, "/project")
			if schema == nil || schema.Dialect == nil || *schema.Dialect != "postgres" {
				t.Fatal("missing PostgreSQL contract")
			}
			table, ok := schema.Models.Get("Post")
			if !ok || len(table.Indexes) != test.indexes {
				t.Fatalf("expected %d indexes, got %+v", test.indexes, table)
			}
			redundant := checkRedundantSchemaIndexes(context, "/project", schemaIndexOptions{})
			checkContractFinding(t, redundant, "db/blog.prisma", 11)
			missing := checkSchemaFile(context, "/project")
			if len(missing) != test.missing {
				t.Fatalf("missing FK warnings = %d, want %d", len(missing), test.missing)
			}
			if test.missing > 0 {
				checkContractFinding(t, missing, "db/blog.prisma", 8)
			}
		})
	}
}

func TestPrisma8GeneratedIndexIsNotAnExtraUserIndex(t *testing.T) {
	source := strings.Replace(contractText, `, map: "by_id"`, "", 1)
	files := schemaProject(map[string]string{"contract.prisma": source})
	context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
	if got := checkRedundantSchemaIndexes(context, "/project", schemaIndexOptions{}); len(got) != 0 {
		t.Fatal("Prisma removes an unnamed plain index identical to the primary key during emission")
	}
}

func TestPrisma8CompositeForeignKeyAndConfig(t *testing.T) {
	const source = `// use prisma-8
capabilities { +postgres18 +postgresDriver }
model Purchase {
  tenant Int
  userId Int
  user User @relation(fields: [tenant, userId], references: [tenant, id])
  @@index([tenant])
}`
	files := schemaProject(map[string]string{
		"prisma.config.ts": "definePrismaConfig({ orm: ormConfig({contract: { path: './db/store.prisma' }}) })",
		"db/store.prisma":  source,
	})
	context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
	checkContractFinding(t, checkRedundantSchemaIndexes(context, "/project", schemaIndexOptions{}), "db/store.prisma", 7)
}

func TestPrismaCompositeForeignKeyIndexOrder(t *testing.T) {
	const source = `datasource db { provider = "postgresql" }
model Purchase {
  id Int @id
  tenant Int
  userId Int @map("user_id")
  user User @relation(fields: [tenant, userId], references: [tenant, id])
  INDEX
}
model User {
  tenant Int
  id Int
  @@id([tenant, id])
}`
	for _, example := range []struct {
		index   string
		missing int
	}{
		{"@@index([tenant, userId])", 0},
		{"@@index([userId, tenant])", 0},
		{"@@unique([userId, tenant, id])", 0},
		{"@@index([id, userId, tenant])", 1},
		{"@@index([userId, id, tenant])", 1},
		{"@@index([userId])", 1},
		{`@@index([userId, tenant], where: raw("id > 0"))`, 1},
		{"@@index([userId, tenant], type: Gin)", 1},
	} {
		files := schemaProject(map[string]string{"schema.prisma": strings.Replace(source, "INDEX", example.index, 1)})
		context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
		if got := checkSchemaFile(context, "/project"); len(got) != example.missing {
			t.Errorf("%s: got %d missing FK warnings, want %d", example.index, len(got), example.missing)
		}
	}
}

func TestPrisma8SQLiteAndLegacySchema(t *testing.T) {
	sqlite := strings.ReplaceAll(strings.ReplaceAll(contractText, "postgres18", "sqlite3_39"), "postgresDriver", "sqliteDriver")
	files := schemaProject(map[string]string{"src/prisma/contract.prisma": sqlite})
	schema := LoadPrismaSchema(files, "/project")
	if schema == nil || schema.Dialect == nil || *schema.Dialect != "sqlite" {
		t.Fatal("missing SQLite contract")
	}
	legacy := "datasource db { provider = \"postgresql\" }\n" + contractText[strings.Index(contractText, "model Post"):]
	files = schemaProject(map[string]string{"schema.prisma": legacy, "contract.prisma": sqlite})
	context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
	found := checkSchemaFile(context, "/project")
	if len(found) != 1 || found[0].File() != "schema.prisma" {
		t.Fatalf("expected legacy foreign key warning, got %v", found)
	}
}

func TestPrisma8EmittedContract(t *testing.T) {
	const emitted = `{"formatVersion":1,"targetFamily":"sql","target":"postgres",
	"domain":{"namespaces":{"public":{"models":{"Post":{"storage":{"namespaceId":"public","table":"posts",
	"fields":{"authorId":{"column":"author_id"},"title":{"column":"title"}}}}}}}},
	"storage":{"namespaces":{"public":{"entries":{"table":{"posts":{
	"columns":{"author_id":{"dataType":"pg/int4"},"title":{"dataType":"pg/text"}},
	"indexes":[{"columns":["author_id"],"name":"by_author","where":null},{"columns":["title"],"name":"by_title"},
	{"columns":["title"],"name":"partial","where":{"active":true}}],
	"uniques":[{"columns":["title"],"where":null}],
	"foreignKeys":[{"index":{"name":"by_author"},"source":{"columns":["author_id"]},"target":{"tableName":"User","columns":["id"]}}]
	}}}}}}}`
	files := schemaProject(map[string]string{
		"prisma.config.ts": "export default definePrismaConfig({ orm: ormConfig({ contract: './db/contract.ts' }) })",
		"db/contract.ts":   "export const contract = defineContract({}, ({ model }) => ({\n  Post: model('Post', {}),\n}))",
		"db/contract.json": emitted,
	})
	schema := LoadPrismaSchema(files, "/project")
	if schema == nil {
		t.Fatal("missing emitted contract")
	}
	post, ok := schema.Models.Get("Post")
	if !ok || post.DbName != "posts" || !post.Columns.Has("authorId") || len(post.Indexes) != 3 {
		t.Fatalf("unexpected storage model: %+v", post)
	}
	context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
	checkContractFinding(t, checkRedundantSchemaIndexes(context, "/project", schemaIndexOptions{}), "db/contract.ts", 2)
	if got := checkSchemaFile(context, "/project"); len(got) != 0 {
		t.Fatal("the emitted foreign key index already covers authorId")
	}

	// The emitted contract uses physical column names for both the FK and its index.
	composite := strings.NewReplacer(
		`"columns":["author_id"],"name"`, `"columns":["title","author_id"],"name"`,
		`"source":{"columns":["author_id"]}`, `"source":{"columns":["author_id","title"]}`,
		`"columns":["id"]`, `"columns":["id","title"]`,
	).Replace(emitted)
	for _, example := range []struct {
		contract string
		missing  int
	}{
		{composite, 0},
		{strings.Replace(composite, `["title","author_id"]`, `["title"]`, 1), 1},
	} {
		compositeFiles := schemaProject(map[string]string{
			"prisma.config.ts": "export default definePrismaConfig({ orm: ormConfig({ contract: './db/contract.ts' }) })",
			"db/contract.ts":   "export const contract = defineContract({}, ({ model }) => ({ Post: model('Post', {}) }))",
			"db/contract.json": example.contract,
		})
		context = &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: compositeFiles}}
		if got := checkSchemaFile(context, "/project"); len(got) != example.missing {
			t.Errorf("mapped composite key: got %d warnings, want %d", len(got), example.missing)
		}
	}
}

func TestPrisma8ConfigCapabilities(t *testing.T) {
	source := "// use prisma-8\n" + contractText[strings.Index(contractText, "model Post"):]
	files := schemaProject(map[string]string{
		"prisma.config.ts": "ormConfig({ contract: { path: './blog.prisma', requiredCapabilities: [...postgres18, ...postgresDriver] } })",
		"blog.prisma":      strings.Replace(source, "[id])", "[id], index: false)", 1),
	})
	context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
	checkContractFinding(t, checkSchemaFile(context, "/project"), "blog.prisma", 4)
}

func TestPrisma8EmittedContractUnavailable(t *testing.T) {
	for _, contents := range []string{"", "{", `{"formatVersion":1,"targetFamily":"sql","target":"postgres"}`} {
		project := map[string]string{
			"prisma.config.ts": "ormConfig({ contract: './contract.ts', output: './build/models.json' })",
			"contract.ts":      "throw new Error('do not execute')",
		}
		if contents != "" {
			project["build/models.json"] = contents
		}
		files := &schemaReadTestFS{UnreadableFS: testprogram.UnreadableFS{FS: schemaProject(project)}}
		if LoadPrismaSchema(files, "/project") != nil || len(files.skipped) != 1 || files.skipped[0] != "/project/build/models.json" {
			t.Errorf("expected one skipped contract output, got %v", files.skipped)
		}
	}
}

func checkContractFinding(t *testing.T, findings []*rule.Finding, file string, line int) {
	t.Helper()
	if len(findings) != 1 || findings[0].File() != file || findings[0].Line() != line {
		t.Fatalf("expected one finding at %s:%d, got %v", file, line, findings)
	}
	if version, _ := findings[0].Get("prismaVersion"); version != 8 {
		t.Fatalf("expected Prisma 8 metadata, got %v", version)
	}
}
