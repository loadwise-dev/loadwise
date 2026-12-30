package ormprisma

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestEntityClassesDecoratorBoundary(t *testing.T) {
	options := ast.SourceFileParseOptions{FileName: "/app/account.ts", Path: "/app/account.ts"}
	for _, example := range []struct {
		source string
		count  int
	}{
		{"class Account {}", 0},
		{"@EntityRepository()\nclass Account {}", 0},
		{"@EntityRepository()\nclass Helper {}\n@Entity()\nclass Account {}", 2},
	} {
		file := parser.ParseSourceFile(options, example.source, core.ScriptKindTS)
		if count := len(entityClasses(file)); count != example.count {
			t.Errorf("entityClasses(%q) returned %d classes, want %d", example.source, count, example.count)
		}
	}
}

func BenchmarkEntityClassesWithoutDecorator(b *testing.B) {
	for _, size := range []struct {
		name  string
		lines int
	}{{"small", 256}, {"large", 5120}} {
		b.Run(size.name, func(b *testing.B) {
			source := "export function total(amount: number) {\n" + strings.Repeat("  amount += 1\n", size.lines) + "  return amount\n}"
			file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/app/total.ts", Path: "/app/total.ts"}, source, core.ScriptKindTS)
			b.ReportAllocs()
			for b.Loop() {
				entityClasses(file)
			}
		})
	}
}

func TestRedundantNodeOnLine(t *testing.T) {
	const source = "@Entity()\r\nclass Account {\u2028  @Index('ix')\n  name: string\n}"
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/app/account.ts", Path: "/app/account.ts"}, source, core.ScriptKindTS)
	classes := entityClasses(file)
	if len(classes) != 1 {
		t.Fatalf("got %d entities", len(classes))
	}
	declaration := classes[0]
	target := nodeOnLine(declaration, 3)
	if target == nil || !ast.IsPropertyDeclaration(target) {
		t.Fatal("expected the outermost node on the decorator line")
	}
	if nodeOnLine(declaration, 6) != nil {
		t.Fatal("unexpected node past end of declaration")
	}
	if !sameFile("/app", "./models/../account.ts", "/app/account.ts") {
		t.Fatal("failed to resolve a relative declaration path")
	}
}

func TestMigrationTextMissingFile(t *testing.T) {
	scan := &rule.Scan{CurrentDirectory: "/project", FS: schemaProject(map[string]string{})}
	program := &rule.Program{Scan: scan, FS: scan.FS}
	context := &rule.Context{Program: program, Scan: scan}
	texts := map[string]string{}
	if text, ok := migrationText(context, texts, "/project/migrations/missing.sql"); ok || text != "" {
		t.Fatalf("migrationText(missing) = (%q, %v), want (\"\", false)", text, ok)
	}
	if notes := program.TakeNotesSince(0); len(notes) != 0 {
		t.Fatalf("unexpected note for missing migration: %+v", notes)
	}
	unreadable := &testprogram.UnreadableFS{
		FS:    schemaProject(map[string]string{"migrations/bad.sql": "CREATE INDEX ix ON t(a);"}),
		Paths: []string{"/project/migrations/bad.sql"},
	}
	unreadableScan := &rule.Scan{CurrentDirectory: "/project", FS: unreadable}
	unreadableProgram := &rule.Program{Scan: unreadableScan, FS: unreadable}
	unreadableCtx := &rule.Context{Program: unreadableProgram, Scan: unreadableScan}
	if text, ok := migrationText(unreadableCtx, texts, "/project/migrations/bad.sql"); ok || text != "" {
		t.Fatalf("migrationText(unreadable) = (%q, %v), want (\"\", false)", text, ok)
	}
	notes := unreadableProgram.TakeNotesSince(0)
	if len(notes) != 1 || !strings.Contains(notes[0].Line, "its migration index checks were skipped") {
		t.Fatalf("expected unreadable migration note, got %+v", notes)
	}
}

func TestRedundantKeyComparison(t *testing.T) {
	key := comparableKey{ParsedKey: model.ParsedKey{Column: "name", Spelling: "Name", Ordering: "desc", Opclass: "text_ops", Columns: []string{"name"}}}
	original := key
	key.direction = "asc"
	key.Spelling = "other"
	if !sameIndexKey(key, original) {
		t.Fatal("ascending or spelling changed comparison")
	}
	key.direction = "desc"
	if sameIndexKey(key, original) || keyLabel(key) != "other desc" {
		t.Fatal("direction missing from comparison or label")
	}
	for _, different := range []model.ParsedKey{
		{Column: "name"},
		{Opclass: "text_ops"},
		{Ordering: "desc"},
		{Expression: "lower(name)"},
		{Columns: []string{}},
	} {
		if sameIndexKey(comparableKey{}, comparableKey{ParsedKey: different}) {
			t.Errorf("ignored key attribute %+v", different)
		}
	}
	original.Columns = []string{"name", "id"}
	reversed := original
	reversed.Columns = []string{"id", "name"}
	if sameIndexKey(original, reversed) {
		t.Fatal("ignored column order")
	}
}

func TestRedundantIndexRankingAndOrder(t *testing.T) {
	keys := []model.SchemaIndexKey{{Column: "id"}}
	indexes := schemaIndexes([]model.SchemaIndex{
		{Name: "first", Keys: keys},
		{Name: "long", Keys: []model.SchemaIndexKey{{Column: "id", Direction: "asc"}, {Column: "name"}}},
		{Name: "unique", Keys: keys, Unique: true},
		{Name: "primary", Keys: keys, Unique: true, Primary: true},
		{Name: "second", Keys: keys, Method: "BTREE"},
		{Name: "partial", Keys: keys, Predicate: "active"},
		{Name: "hash", Keys: keys, Method: "hash"},
		{Name: "reverse", Keys: []model.SchemaIndexKey{{Column: "id", Direction: "desc"}}},
		{Name: "expression", Keys: []model.SchemaIndexKey{{Column: "id", Expression: "lower(id)"}}},
	})
	var results []string
	for _, found := range redundantIndexes(indexes) {
		results = append(results, found.index.name+"/"+found.covering.name)
	}
	if !slices.Equal(results, []string{"first/primary", "unique/primary", "second/primary"}) {
		t.Fatalf("ranking = %v", results)
	}
	if isCoveredBy(indexes[2], 2, indexes[1], 1) {
		t.Fatal("longer index cannot replace unique prefix")
	}
	duplicates := redundantIndexes([]comparableIndex{indexes[0], indexes[4]})
	if len(duplicates) != 1 || duplicates[0].index.name != "second" {
		t.Fatal("first equal-rank declaration must win")
	}
}

func TestRedundantSuggestionAndLabels(t *testing.T) {
	index := comparableIndex{name: "ix\"a", constraint: true, unique: true}
	if got := dropSuggestion(index, "db.users", "postgres"); got != `ALTER TABLE "db"."users" DROP CONSTRAINT "ix""a";` {
		t.Fatal(got)
	}
	index.name = "ix`a"
	if got := dropSuggestion(index, "db.users", "mysql"); got != "ALTER TABLE `db`.`users` DROP INDEX `ix``a`;" {
		t.Fatal(got)
	}
	if dropSuggestion(index, "db.users", "mongo") != "" {
		t.Fatal("unexpected MongoDB suggestion")
	}
	indexes := schemaIndexes([]model.SchemaIndex{
		{Name: "a", Keys: []model.SchemaIndexKey{{Column: "id"}}, Source: "indexes"},
		{Name: "b", Keys: []model.SchemaIndexKey{{Column: "id"}, {Column: "name", Direction: "desc"}}},
	})
	message, details := findingParts(redundantIndexes(indexes)[0], tableLabel{name: "Users", orm: model.SchemaOrmSequelize}, "sqlite")
	expected := "Index `a` (id) on `Users` is a leading prefix of index `b` (id, name desc), so it serves no lookup the longer index cannot and only adds write cost and memory. Remove its entry from the model's `indexes` and drop it in a migration; `sequelize.sync({ alter: true })` recreates every index the model declares."
	if message != expected || details.String("suggestion") != `DROP INDEX "a";` || !slices.Equal(details.Keys(), []string{"suggestion", "redundantIndex", "coveringIndex"}) {
		t.Fatalf("%s %v", message, details.Keys())
	}
	if got := capitalized("ßeta"); got != "SSeta" {
		t.Fatalf("capitalized() = %q", got)
	}
}

func TestMigrationIndexNamesAfterRename(t *testing.T) {
	const initial = `CREATE INDEX narrow ON orders (owner);
CREATE INDEX "byFolder" ON orders (owner, "folderId");`
	const renamed = `ALTER TABLE orders RENAME COLUMN "folderId" TO "groupId";
ALTER INDEX "byFolder" RENAME TO "byGroup";`
	for _, example := range []struct {
		change, covering string
	}{
		{renamed, "index `byGroup` (owner, groupId)"},
		{renamed + `DROP INDEX "byGroup";`, ""},
		{`ALTER TABLE other RENAME COLUMN "folderId" TO "groupId";`, "index `byFolder` (owner, folderId)"},
		{`ALTER TABLE orders RENAME COLUMN owner TO buyer;`, "index `byFolder` (buyer, folderId)"},
	} {
		files := schemaProject(map[string]string{"migration/001.sql": initial, "migration/002.sql": example.change})
		context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
		findings := migrationFindings(context, "/project", "postgres", nil)
		if example.covering == "" && len(findings) == 0 {
			continue
		}
		if len(findings) != 1 || findings[0].String("coveringIndex") != example.covering {
			t.Errorf("%s: want %q, got %v", example.change, example.covering, findings)
		}
	}
}

func TestMigrationChecksDeployedIndexes(t *testing.T) {
	const initial = `CREATE INDEX by_owner ON public.items (owner);
CREATE INDEX by_owner_date ON public.items (owner, created_at);`
	const replay = `CREATE INDEX CONCURRENTLY IF NOT EXISTS by_owner ON public.items (owner);`
	const rename = `DO $$
DECLARE entry record;
BEGIN
 FOR entry IN SELECT * FROM (VALUES ('by_owner', 'by_user'), ('another', 'other'))
    AS names(before_name, after_name)
 LOOP
   IF entry.before_name IS NOT NULL THEN
     EXECUTE format('ALTER INDEX %I.%I RENAME TO %I', 'public', entry.before_name, entry.after_name);
   END IF;
 END LOOP;
END $$;`
	for _, example := range []struct {
		name, first, next, reason string
	}{
		{"conditional rename", initial, rename, "rename"},
		{"covering name changed", initial, strings.Replace(rename, "'by_owner'", "'by_owner_date'", 1), "rename"},
		{"repeated concurrent creation", initial, replay, "IF NOT EXISTS"},
		{"unrelated name", initial, strings.Replace(rename, "'by_owner'", "'elsewhere'", 1), ""},
		{"another statement", initial, strings.Replace(rename, "ALTER INDEX", "ALTER TABLE", 1), ""},
		{"name only a target", initial, strings.Replace(rename, "'by_owner', 'by_user'", "'legacy', 'by_owner'", 1), ""},
		{"later ordinary DDL", initial, "CREATE INDEX other ON items (id);", ""},
		{"first concurrent build", "CREATE INDEX by_owner_date ON public.items (owner, created_at);", replay, ""},
	} {
		t.Run(example.name, func(t *testing.T) {
			files := schemaProject(map[string]string{"migrations/001.sql": example.first, "migrations/002.sql": example.next})
			context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
			findings := migrationFindings(context, "/project", "postgres", nil)
			if len(findings) != 1 {
				t.Fatalf("got %d findings, want one", len(findings))
			}
			message, suggestion := findings[0].String("message"), findings[0].String("suggestion")
			if example.reason == "" {
				if suggestion != `DROP INDEX CONCURRENTLY "by_owner";` {
					t.Errorf("unexpected change to ordinary advice: %s", suggestion)
				}
				return
			}
			if !strings.Contains(message, example.reason) || !strings.Contains(suggestion, "new migration") ||
				!strings.Contains(suggestion, "keep the existing index") || strings.Contains(strings.ToLower(message+suggestion), "drop") {
				t.Errorf("expected guidance to verify current indexes, got %s %s", message, suggestion)
			}
		})
	}
}

func TestMigrationConstraintNamesAfterRename(t *testing.T) {
	const initial = `CREATE TABLE items (id INT, CONSTRAINT "Original_pk" PRIMARY KEY (id));
CREATE UNIQUE INDEX duplicate_id ON items (id);`
	const renamed = `ALTER TABLE ONLY items RENAME CONSTRAINT "Original_pk" TO items_pk;`
	for _, example := range []struct {
		change, covering string
	}{
		{renamed, "the primary key `items_pk` (id)"},
		{renamed + `ALTER TABLE items DROP CONSTRAINT IF EXISTS items_pk;`, ""},
		{renamed + `ALTER TABLE other DROP CONSTRAINT items_pk;`, "the primary key `items_pk` (id)"},
		{`ALTER TABLE other RENAME CONSTRAINT "Original_pk" TO other_pk;`, "the primary key `Original_pk` (id)"},
	} {
		files := schemaProject(map[string]string{"migration/001.sql": initial, "migration/002.sql": example.change})
		context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
		findings := migrationFindings(context, "/project", "postgres", nil)
		if example.covering == "" && len(findings) == 0 {
			continue
		}
		if len(findings) != 1 || findings[0].String("coveringIndex") != example.covering {
			t.Errorf("%s: want %q, got %v", example.change, example.covering, findings)
		}
	}
}

func TestMigrationReplacementUsesNewConstraint(t *testing.T) {
	const initial = "CREATE TABLE items (id INT, owner INT, UNIQUE (id, owner));"
	const replacement = "class Rebuild { async up() {" +
		"db.query(`CREATE TABLE temp_items (id INT, kind TEXT, owner INT, UNIQUE (id, kind, owner))`);" +
		"db.query(`DROP TABLE \"items\"`); db.query(`ALTER TABLE temp_items RENAME TO \"items\"`);" +
		"db.query(`CREATE INDEX lookup ON items (id)`);" +
		"} async down() { db.query(`DROP TABLE items`); } }"
	files := schemaProject(map[string]string{"migration/001.sql": initial, "migration/002.js": replacement})
	context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
	findings := migrationFindings(context, "/project", "sqlite", nil)
	if len(findings) != 1 || !strings.Contains(findings[0].String("coveringIndex"), "(id, kind, owner)") {
		t.Fatalf("expected only the replacement constraint, got %v", findings)
	}
}

func TestMigrationTableDroppedInTemplate(t *testing.T) {
	const sql = "CREATE INDEX head ON items (sku); CREATE UNIQUE INDEX pair ON items (sku, price);"
	for _, example := range []struct {
		statement string
		want      int
	}{
		{`DROP TABLE IF EXISTS "items"`, 0},
		{`DROP TABLE other, "main"."items"`, 0},
		{`DROP TABLE IF EXISTS "other"`, 1},
		{`DROP TABLE IF EXISTS "items_old"`, 1},
	} {
		files := schemaProject(map[string]string{
			"migration/001.sql": sql,
			"migration/002.js":  "async function up() { await db.query(`" + example.statement + "`) }",
		})
		context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
		if got := len(migrationFindings(context, "/project", "postgres", nil)); got != example.want {
			t.Errorf("%q got %d, want %d", example.statement, got, example.want)
		}
	}
}

func TestInMemoryMigrationCases(t *testing.T) {
	const first = "db.query('CREATE TABLE boxes (id UUID UNIQUE PRIMARY KEY)');"
	const second = "db.query('CREATE TABLE boxes (id UUID PRIMARY KEY)');"
	const duplicate = "db.query('CREATE INDEX extra ON boxes(id)');"
	for _, example := range []struct {
		name, storage, setup, initial, next string
		want                                int
	}{
		{"fresh database per test", ":memory:", "", first, second, 0},
		{"same test", ":memory:", "", first + duplicate, second, 1},
		{"fixture and test", ":memory:", first, duplicate, "", 1},
		{"persistent database", "db.sqlite", "", first, duplicate, 1},
	} {
		t.Run(example.name, func(t *testing.T) {
			source := "describe('📦', () => { beforeEach(() => { db = new Sequelize({dialect:'sqlite', storage:'" + example.storage + "'}); });" +
				"describe('suite', () => {beforeEach(() => {" + example.setup + "}); afterEach(async () => {await client.dropAllTables()});" +
				"it('first', async () => {" + example.initial + "}); it('second', async () => {" + example.next + "}); }); });"
			files := schemaProject(map[string]string{"migrations/e2e.test.js": source})
			context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
			if got := len(migrationFindings(context, "/project", "sqlite", nil)); got != example.want {
				t.Fatalf("got %d findings, want %d", got, example.want)
			}
		})
	}
}

func TestSeparateMigrationFixtures(t *testing.T) {
	const unique = "CREATE TABLE products (sku text UNIQUE);"
	const duplicate = "CREATE INDEX extra ON products (sku);"
	fixture := func(sql string) string {
		return "describe('catalog 🪴', () => { " +
			"beforeEach(async () => { await createTestDatabase(name); await db.query('" + sql + "') }); " +
			"afterEach(async () => { await dropTestDatabase(name) }); });"
	}
	for _, example := range []struct {
		name, first, second string
		want                int
	}{
		{"two independent fixtures", fixture(unique), fixture(unique), 0},
		{"one fixture and one real sequence", fixture(unique), "db.query('" + unique + "')", 0},
		{"redundant within fixture", fixture(unique + duplicate), fixture(unique), 1},
		{"actual DDL across spec files", "db.query('" + unique + "')", "db.query('" + duplicate + "')", 1},
		{"unrelated hooks", fixture("") + "db.query('" + unique + "')", "db.query('" + duplicate + "')", 1},
		{"unrelated database", strings.Replace(fixture(unique), "dropTestDatabase(name)", "dropTestDatabase(other)", 1), "db.query('" + duplicate + "')", 1},
		{"commented cleanup", strings.Replace(fixture(unique), "await dropTestDatabase(name)", "/* await dropTestDatabase(name) */", 1), "db.query('" + duplicate + "')", 1},
	} {
		t.Run(example.name, func(t *testing.T) {
			files := schemaProject(map[string]string{
				"migrations/e2e/001.spec.ts": example.first,
				"migrations/e2e/002.test.js": example.second,
			})
			context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
			if got := len(migrationFindings(context, "/project", "postgres", nil)); got != example.want {
				t.Fatalf("got %d findings, want %d", got, example.want)
			}
		})
	}
}

func TestMigrationIndexInIntegrationCase(t *testing.T) {
	const narrow = "CREATE INDEX sku_idx ON items (sku);"
	const wide = "CREATE INDEX sku_price_idx ON items (sku, price);"
	const hooks = "beforeAll(async () => { await setup() }); afterAll(async () => { await teardown() });"
	const body = "test('retry 🪴', async () => { await db.raw('"
	const end = "') });"
	for _, example := range []struct {
		name, source string
		want         int
	}{
		{"independent test", hooks + body + wide + end, 0},
		{"duplicate in test", hooks + body + wide + narrow + end, 1},
		{"real migration", hooks + "export async function up() { await db.raw('" + wide + "') }", 1},
		{"outside test", hooks + body + "SELECT 1" + end + "db.raw('" + wide + "')", 1},
	} {
		t.Run(example.name, func(t *testing.T) {
			files := schemaProject(map[string]string{
				"migrations/001.sql":                        narrow,
				"migrations/__tests__/retry.integration.ts": example.source,
			})
			context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
			if got := len(migrationFindings(context, "/project", "postgres", nil)); got != example.want {
				t.Fatalf("got %d findings, want %d", got, example.want)
			}
		})
	}
}

func TestMigrationDialectDumpIndexes(t *testing.T) {
	const primaryDDL = "ALTER TABLE ONLY public.items ADD CONSTRAINT items_sku_key UNIQUE (sku);"
	const ordinary = "CREATE INDEX sku_idx ON public.items USING btree (sku);"
	const mysql = "CREATE TABLE items (sku varchar(24), UNIQUE KEY sku (sku));"
	const h2 = "CREATE UNIQUE INDEX embedded_sku ON items (sku);"
	for _, example := range []struct {
		name, postgres, suggestion string
	}{
		{"sole constraint", primaryDDL, ""},
		{"local copy", primaryDDL + ordinary, `DROP INDEX CONCURRENTLY "sku_idx";`},
		{"constraint added after equivalent index", "CREATE UNIQUE INDEX extra ON public.items (sku);" + primaryDDL, `DROP INDEX CONCURRENTLY "extra";`},
	} {
		t.Run(example.name, func(t *testing.T) {
			files := schemaProject(map[string]string{
				"migrations/init/schema_postgres.sql": example.postgres,
				"migrations/init/schema_mysql.sql":    mysql,
				"migrations/init/schema_h2.sql":       h2,
			})
			context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
			findings := migrationFindings(context, "/project", "mysql", nil)
			if example.suggestion == "" {
				if len(findings) != 0 {
					t.Errorf("unexpected comparison: %s", findings[0].String("message"))
				}
				return
			}
			if len(findings) != 1 {
				t.Fatalf("got %d findings, want one", len(findings))
			}
			if got := findings[0].String("suggestion"); got != example.suggestion || !strings.Contains(findings[0].String("coveringIndex"), "items_sku_key") {
				t.Errorf("got %q covering %q", got, findings[0].String("coveringIndex"))
			}
		})
	}
}

func TestEmbeddedDumpKeepsLocalOverlap(t *testing.T) {
	files := schemaProject(map[string]string{
		"migrations/db_h2.sql": "CREATE INDEX by_id ON items (id); CREATE INDEX by_pair ON items (id, price);",
		"migrations/db_pg.sql": "CREATE UNIQUE INDEX by_key ON items (id);",
	})
	context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
	findings := migrationFindings(context, "/project", "postgres", nil)
	if len(findings) != 1 || !strings.Contains(findings[0].String("coveringIndex"), "by_pair") ||
		strings.Contains(findings[0].String("suggestion"), "DROP ") {
		t.Fatalf("expected only the local H2 overlap without PostgreSQL advice, got %v", findings)
	}
}

func TestMigrationDumpUsesCurrentConstraint(t *testing.T) {
	const schemaSQL = `ALTER TABLE ONLY public.items ADD CONSTRAINT old_pair UNIQUE (sku, price);
CREATE INDEX by_sku ON public.items USING btree (sku);`
	const changes = `databaseChangeLog:
  - changeSet:
      id: init
      author: db
      changes:
        - sqlFile:
            dbms: postgresql
            path: seed/catalog_postgres.sql
            relativeToChangelogFile: true
        - sqlFile:
            dbms: mysql
            path: seed/catalog_mysql.sql
            relativeToChangelogFile: true
  - changeSet:
      id: remove-pair
      author: db
      changes:
        - dropUniqueConstraint:
            tableName: items
            constraintName: old_pair
      rollback:
        - addUniqueConstraint:
            tableName: items
            constraintName: old_pair
            columnNames: sku, price
  - changeSet:
      id: unique-sku
      author: db
      changes:
        - addUniqueConstraint:
            tableName: items
            constraintName: only_sku
            columnNames: sku
`
	files := schemaProject(map[string]string{
		"migrations/seed/catalog_postgres.sql": schemaSQL,
		"migrations/seed/catalog_mysql.sql":    "CREATE TABLE items (sku int);",
		"migrations/catalog.yaml":              changes,
	})
	context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
	findings := migrationFindings(context, "/project", "", nil)
	if len(findings) != 1 {
		t.Fatalf("got %d findings, want one", len(findings))
	}
	if got := findings[0].String("coveringIndex"); got != "unique constraint `only_sku` (sku)" {
		t.Fatalf("got %q, expected the replacement constraint", got)
	}
}

func TestMigrationDialectSiblings(t *testing.T) {
	const first = "CREATE INDEX head ON items (sku);"
	const second = "CREATE INDEX covering ON items (sku, price);"
	for _, example := range []struct {
		name       string
		files      map[string]string
		suggestion string
	}{
		{"different databases", map[string]string{
			"migrations/sqlite/001.sql":   first,
			"migrations/postgres/002.sql": second,
		}, ""},
		{"different dump dialects across versions", map[string]string{
			"migrations/001.pg.sql":    first,
			"migrations/001.mysql.sql": second,
			"migrations/002.pg.sql":    second,
			"migrations/002.mysql.sql": "DROP INDEX head;",
		}, `DROP INDEX CONCURRENTLY "head";`},
		{"standalone suffix stays in history", map[string]string{
			"migrations/001_mysql.sql": first,
			"migrations/002.sql":       second,
		}, `DROP INDEX CONCURRENTLY "head";`},
		{"mysql local overlap", map[string]string{
			"migrations/seed-mysql.sql": first + second,
			"migrations/seed-h2.sql":    "DROP INDEX head;",
		}, "ALTER TABLE `items` DROP INDEX `head`;"},
		{"drop in another database", map[string]string{
			"migrations/SQLite/001.sql":    first,
			"migrations/SQLite/002.sql":    second,
			"migrations/sqlserver/003.sql": "DROP INDEX head;",
		}, `DROP INDEX "head";`},
		{"drop in the same database", map[string]string{
			"migrations/sqlite/001.sql":   first,
			"migrations/sqlite/002.sql":   second,
			"migrations/sqlite/003.sql":   "DROP INDEX head;",
			"migrations/postgres/001.sql": first,
		}, ""},
		{"same database through version folders", map[string]string{
			"migrations/mysql/v1/001.sql": first,
			"migrations/mysql/v2/002.sql": second,
			"migrations/postgres/001.sql": first,
		}, "ALTER TABLE `items` DROP INDEX `head`;"},
		{"ordinary subfolders", map[string]string{
			"migrations/001/migration.sql": first,
			"migrations/002/migration.sql": second,
		}, `DROP INDEX CONCURRENTLY "head";`},
		{"single dialect folder and shared migrations", map[string]string{
			"migrations/001.sql":          first,
			"migrations/postgres/002.sql": second,
		}, `DROP INDEX CONCURRENTLY "head";`},
	} {
		t.Run(example.name, func(t *testing.T) {
			context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: schemaProject(example.files)}}
			findings := migrationFindings(context, "/project", "postgres", nil)
			if example.suggestion == "" {
				if len(findings) != 0 {
					t.Errorf("unexpected comparison: %s", findings[0].String("message"))
				}
				return
			}
			if len(findings) != 1 {
				t.Fatalf("got %d findings, want one", len(findings))
			}
			if got := findings[0].String("suggestion"); got != example.suggestion {
				t.Errorf("got %q, want %q", got, example.suggestion)
			}
		})
	}
}

func TestMigrationConstraintsCanShareAnIndex(t *testing.T) {
	const table = "CREATE TABLE accounts (id INT, CONSTRAINT uq UNIQUE (id), PRIMARY KEY (id));"
	for _, example := range []struct {
		dialect, sql string
		mayShare     bool
	}{
		{"", table, true},
		{"sqlite", table, true},
		{"mysql", table, false},
		{"postgres", table, true},
		{"postgres", "CREATE TABLE accounts (id INT PRIMARY KEY); ALTER TABLE accounts ADD CONSTRAINT uq UNIQUE (id);", false},
		{"", "CREATE TABLE accounts (id INT PRIMARY KEY); CREATE UNIQUE INDEX uq ON accounts (id);", false},
		{"", "CREATE TABLE accounts (id INT PRIMARY KEY); ALTER TABLE accounts ADD CONSTRAINT uq UNIQUE (id);", false},
	} {
		files := schemaProject(map[string]string{"migrations/001.sql": example.sql})
		context := &rule.Context{Scan: &rule.Scan{CurrentDirectory: "/project", FS: files}}
		findings := migrationFindings(context, "/project", example.dialect, nil)
		if len(findings) != 1 {
			t.Fatalf("%s: got %d findings", example.sql, len(findings))
		}
		message := findings[0].String("message")
		suggestion := findings[0].String("suggestion")
		if example.mayShare {
			if !strings.Contains(message, "one index for both constraints") || suggestion != "" {
				t.Errorf("expected a review without a drop suggestion, got %q and %q", message, suggestion)
			}
		} else if !strings.Contains(message, "write cost") || suggestion == "" {
			t.Errorf("dialect %q, SQL %s: %s (suggestion %q)", example.dialect, example.sql, message, suggestion)
		}
	}
}

func TestConstraintIndexCautionExcludesORMsAndPrefixes(t *testing.T) {
	index := comparableIndex{name: "uq", constraint: true, unique: true, file: "schema.ts", keys: []comparableKey{{}}}
	primary := index
	primary.primary = true
	found := redundantIndex{index, primary}
	message, _ := findingParts(found, tableLabel{name: "users", orm: model.SchemaOrmSequelize}, "sqlite")
	if !strings.Contains(message, "sequelize.sync") {
		t.Fatal(message)
	}
	found.covering.keys = append(found.covering.keys, comparableKey{})
	if mayShareConstraintIndex(found, "sqlite") {
		t.Fatal("indexes with different key lengths cannot be shared")
	}
}

func TestRedundantMigrationGroupingAndPositions(t *testing.T) {
	directory := "migrations"
	declarations := []model.LiveIndex{
		{IndexCreation: model.IndexCreation{Table: `db."Users"`, Spelling: "first", PlainKeys: true}},
		{IndexCreation: model.IndexCreation{Table: "ignored"}},
		{IndexCreation: model.IndexCreation{Table: "accounts", Spelling: "second"}},
		{IndexCreation: model.IndexCreation{Table: "[users]", Spelling: "third"}},
		{IndexCreation: model.IndexCreation{Table: "users", Spelling: "separate"}, Directory: &directory},
	}
	groups := groupByTable(declarations, jskit.NewSet("ignored"))
	if len(groups) != 3 || len(groups[0]) != 2 || groups[0][0].name != "first" || groups[0][1].name != "third" || groups[1][0].name != "second" || groups[2][0].name != "separate" {
		t.Fatalf("groups = %#v", groups)
	}
	if line, column := lineAndColumn("a\r\n😀x\u2028a", 7); line != 2 || column != 5 {
		t.Fatalf("got %d:%d", line, column)
	}
}

func TestRedundantInheritedAndPrismaFindings(t *testing.T) {
	if got := entityList([]string{"a", "b", "c", "d", "e"}); got != "`a`, `b`, `c` and 2 more" {
		t.Fatal(got)
	}
	line := 5
	table := &model.SchemaTable{Name: "Users", Indexes: []model.SchemaIndex{
		{Keys: []model.SchemaIndexKey{{Column: "id"}}, File: "/prisma/schema.prisma", Line: &line},
		{Keys: []model.SchemaIndexKey{{Column: "id"}}, Primary: true, Unique: true},
	}}
	group := &inheritedGroup{}
	collectInheritedIndexes(table, "/app/entity.ts", "/app", func(index comparableIndex) *inheritedGroup { return group })
	expected := "Index (id) declared in this base class is redundant on every entity that inherits it (`Users`): each has another index that starts with the same columns, so there it only adds write cost and memory. Drop it from the base class."
	if got := inheritedMessage(group); got != expected {
		t.Fatal(got)
	}
	schema := &model.PrismaSchema{Models: jskit.NewMap[string, *model.SchemaTable]()}
	schema.Models.Set("users", table)
	findings := prismaFindings(&rule.Scan{CurrentDirectory: "/app"}, schema)
	if len(findings) != 1 || findings[0].File() != "../prisma/schema.prisma" || findings[0].Line() != 5 || !slices.Equal(findings[0].Keys(), []string{"file", "line", "column", "ruleId", "message", "redundantIndex", "coveringIndex"}) {
		t.Fatalf("%v", findings)
	}
}
