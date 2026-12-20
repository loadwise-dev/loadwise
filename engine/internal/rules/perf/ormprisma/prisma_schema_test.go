package ormprisma

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

type prismaJobFS struct {
	vfs.FS
	program *rule.Program
	probes  int
}

func (files *prismaJobFS) LoadwiseProgram() *rule.Program { return files.program }

func (files *prismaJobFS) FileExists(path string) bool {
	files.probes++
	return files.FS.FileExists(path)
}

func TestPrismaInventoryThroughProgramFileSystem(t *testing.T) {
	const root = "/repo"
	const missing = root + "/new"
	files := &prismaJobFS{}
	startScan := func(paths map[string]any) {
		files.FS = vfstest.FromMap(paths, true)
		files.program = &rule.Program{FS: files, Scan: &rule.Scan{CurrentDirectory: root}}
	}
	startScan(map[string]any{
		root + "/package.json":  "{}",
		root + "/schema.prisma": "model Task {}",
	})
	first := LoadPrismaSchema(files, root)
	delegates := schemaDelegates(files, root)
	if first == nil || !first.Models.Has("Task") || !delegates.Has("task") || LoadPrismaSchema(files, missing) != nil {
		t.Fatal("unexpected first scan")
	}
	probes := files.probes
	wrapped := prismaFileSystem(&rule.Context{Program: files.program, Scan: files.program.Scan})
	if LoadPrismaSchema(files, root) != first || LoadPrismaSchema(wrapped, root) != first ||
		schemaDelegates(files, root) != delegates || schemaDelegates(wrapped, root) != delegates ||
		LoadPrismaSchema(files, missing) != nil || files.probes != probes {
		t.Fatal("the raw program file system and the Prisma wrapper must share cached schemas, misses and delegates")
	}
	startScan(map[string]any{
		root + "/package.json":     "{}",
		root + "/schema.prisma":    "model User {}",
		missing + "/schema.prisma": "model Post {}",
	})
	second := LoadPrismaSchema(files, root)
	added := LoadPrismaSchema(files, missing)
	if second == nil || !second.Models.Has("User") || !schemaDelegates(files, root).Has("user") ||
		added == nil || !added.Models.Has("Post") {
		t.Fatal("the next scan must see changed and newly created schemas")
	}
}

func TestPrismaAttributeSyntax(t *testing.T) {
	const line = `name String @default("a\"//b,)]") @map("c,d") // ignored`
	if got := stripComment(line); got != `name String @default("a\"//b,)]") @map("c,d") ` {
		t.Fatalf("comment split: %q", got)
	}
	if depthChange(line) != 0 {
		t.Fatal("brackets inside a quoted string changed nesting")
	}
	attributes := readAttributes(stripComment(line))
	if len(attributes) != 2 || attributes[0].name != "default" || attributes[1].name != "map" {
		t.Fatalf("attributes: %#v", attributes)
	}
	if value, ok := unquote(attributes[0].args); !ok || value != `a"//b,)]` {
		t.Fatalf("escaped value: %q", value)
	}
	if _, ok := unquote("unquoted"); ok {
		t.Fatal("accepted unquoted value")
	}
	if got := splitTopLevel(`[a,b], {"x": 1, "y": 2}, raw("a,(b"), ,`); !slices.Equal(got, []string{"[a,b]", `{"x": 1, "y": 2}`, `raw("a,(b")`, ""}) {
		t.Fatalf("parts: %#v", got)
	}
	if got := readAttributes(`@@index(broken(`); len(got) != 1 || !got[0].block || got[0].args != "broken(" {
		t.Fatalf("unfinished attribute: %#v", got)
	}
	if keysFromList("[id, broken-key]") != nil || keysFromList("[]") != nil {
		t.Fatal("invalid index key accepted")
	}
	if keys := keysFromList("email(ops: TextPatternOps)"); len(keys) != 1 || keys[0].Opclass != "text_pattern_ops" {
		t.Fatalf("single-key index: %#v", keys)
	}
	field := readField(logicalLine{text: "name String", raw: "\U0001F600 name String"})
	if field == nil || field.column != 4 {
		t.Fatalf("UTF-16 column: %#v", field)
	}
}

func TestParsePrismaSchema(t *testing.T) {
	parsed := parsePrismaSchema([]schemaSource{
		{file: "a.prisma", text: `model Entry {
  id Int @id
  label String @map("my,label") @db.Text @unique(map: "idxLabel")
  tags String[]
  skipped Json @ignore
  category Category
  tenantId Int
  ownerId Int
  owner Owner @relation(fields: [tenantId, ownerId], references: [tenant, id])
  @@index(
    [label(ops: raw("gin_trgm_ops")), id(sort: Desc)],
    type: Gin, map: "idx",
    where: raw("x is not null"))
  @@index(id, type: Wrong)
  @@map("entries")
  @@schema("public")
}
model Ignored { @@ignore }
model Second { id Int @id }`},
		{file: "b.prisma", text: `enum Category { Red }
view EntryView {}
datasource db { provider = "cockroachdb" }
generator client { previewFeatures = ["nativeDistinct", "strictUndefinedChecks"] }`},
	})
	if parsed.Dialect == nil || *parsed.Dialect != "postgres" || !parsed.NativeDistinct || !parsed.StrictUndefinedChecks || !parsed.Views.Has("EntryView") {
		t.Fatalf("schema: %#v", parsed)
	}
	if !slices.Equal(parsed.Models.Keys(), []string{"Entry", "Second"}) {
		t.Fatalf("models: %v", parsed.Models.Keys())
	}
	table, _ := parsed.Models.Get("Entry")
	if table.DbName != "public.entries" || table.Dialect != "postgres" || *table.Column != 7 || !slices.Equal(table.Columns.Keys(), []string{"id", "label", "tags", "category", "tenantId", "ownerId"}) {
		t.Fatalf("model: %#v", table)
	}
	label, _ := table.Columns.Get("label")
	tags, _ := table.Columns.Get("tags")
	category, _ := table.Columns.Get("category")
	ownerID, _ := table.Columns.Get("ownerId")
	if label.DbName != "my,label" || label.NativeType != "Text" || *label.Column != 3 || *label.Line != 3 || tags.Type != "String[]" || category.Type != "enum" {
		t.Fatalf("columns: %#v %#v %#v", label, tags, category)
	}
	if key := ownerID.ForeignKey; key == nil || key.Column != "id" || key.Table != "Owner" || *key.Position != 1 {
		t.Fatalf("foreign key: %#v", key)
	}
	if len(table.Indexes) != 3 || !table.Indexes[0].Primary || table.Indexes[1].Name != "idxLabel" {
		t.Fatalf("indexes: %#v", table.Indexes)
	}
	index := table.Indexes[2]
	if index.Name != "idx" || *index.Line != 10 || index.Method != "gin" || index.Predicate != "x is not null" || len(index.Keys) != 2 || index.Keys[0].Opclass != "gin_trgm_ops" || index.Keys[1].Direction != "desc" {
		t.Fatalf("block index: %#v", index)
	}
}

func TestPrismaSchemaDiscovery(t *testing.T) {
	files := vfstest.FromMap(map[string]string{
		"/repo/pnpm-workspace.yaml":                        "",
		"/repo/package.json":                               "{}",
		"/repo/apps/web/package.json":                      "\uFEFF" + `{"prisma":{"schema":"models"}}`,
		"/repo/apps/web/prisma.config.mts":                 `defineConfig({schema:"bad.prisma"})`,
		"/repo/apps/web/bad.prisma":                        "model Bad {}",
		"/repo/apps/web/models/z.prisma":                   "view Recent {}",
		"/repo/apps/web/models/b/a.prisma":                 "\uFEFF\nmodel Task {}",
		"/repo/apps/web/models/node_modules/ignore.prisma": "model Ignored {}",
		"/repo/packages/db/package.json":                   "invalid",
		"/repo/packages/db/prisma.config.ts":               `defineConfig({ schema: 'data/schema.prisma' })`,
		"/repo/packages/db/data/schema.prisma":             "model EventType {}",
		"/repo/.hidden/package.json":                       "{}",
	}, true)
	context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/repo"}, Program: &rule.Program{FS: files}}
	fileSystem := prismaFileSystem(context)
	const web = "/repo/apps/web"
	if got := findPrismaSchemaFiles(fileSystem, web); !slices.Equal(got, []string{web + "/models/b/a.prisma", web + "/models/z.prisma"}) {
		t.Fatalf("schema files: %v", got)
	}
	parsed := LoadPrismaSchema(fileSystem, web)
	if parsed == nil || !parsed.Models.Has("Task") || !parsed.Views.Has("Recent") || parsed != LoadPrismaSchema(prismaFileSystem(context), web) {
		t.Fatalf("parsed schema: %#v", parsed)
	}
	if got := schemaOwnerDirectories(fileSystem, "apps/web/src"); !slices.Equal(got, []string{web, "/repo", "/repo/packages/db"}) {
		t.Fatalf("owners: %v", got)
	}
	if got := schemaDelegates(fileSystem, web).Keys(); !slices.Equal(got, []string{"task", "recent", "eventType"}) {
		t.Fatalf("workspace delegates: %v", got)
	}
	if got := PackageSchemaDelegates(fileSystem, web+"/node_modules/pkg/client.js").Keys(); !slices.Equal(got, []string{"task", "recent"}) {
		t.Fatalf("package delegates: %v", got)
	}
}
