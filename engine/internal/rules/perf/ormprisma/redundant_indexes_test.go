package ormprisma

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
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

func TestRedundantKeySignature(t *testing.T) {
	key := comparableKey{ParsedKey: model.ParsedKey{Column: "name", Spelling: "Name", Ordering: "desc", Opclass: "text_ops", Columns: []string{"name"}}}
	expected := `["name",null,[["columns",["name"]],["opclass","text_ops"],["ordering","desc"]]]`
	if got := keySignature(key); got != expected {
		t.Fatalf("keySignature() = %s", got)
	}
	key.direction = "asc"
	key.Spelling = "other"
	if got := keySignature(key); got != expected {
		t.Fatalf("ascending or spelling changed comparison: %s", got)
	}
	key.direction = "desc"
	if keySignature(key) == expected || keyLabel(key) != "other desc" {
		t.Fatal("direction missing from comparison or label")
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
