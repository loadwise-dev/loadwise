package schema

import (
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func TestUnquoteAndKeys(t *testing.T) {
	cases := map[string]string{"\"a\"": "a", "`a`": "a", "[a]": "a", " \"s\".\"t\" ": "s\".\"t", "\"": "", "]": "", "a": "a"}
	for input, want := range cases {
		if got := unquote(input); got != want {
			t.Errorf("unquote(%q) = %q, want %q", input, got, want)
		}
	}
	if got := TableKey(`"public"."Users"`); got != "users" {
		t.Errorf("TableKey = %q", got)
	}
	if got := TableSpelling("`Orders`"); got != "Orders" {
		t.Errorf("TableSpelling = %q", got)
	}
}

func TestReadKey(t *testing.T) {
	key := readKey(`"Email" text_pattern_ops DESC`)
	if key.Column != "email" || key.Spelling != "Email" || key.Opclass != "text_pattern_ops" || key.Ordering != "desc" {
		t.Errorf("unexpected key %+v", key)
	}
	collated := readKey(`name COLLATE "C" DESC NULLS LAST`)
	if collated.Opclass != "" || collated.Ordering != `"C" desc nulls last` {
		t.Errorf("unexpected collated key %+v", collated)
	}
	expression := readKey(`lower(email)`)
	if expression.Expression != "lower(email)" || !reflect.DeepEqual(expression.Columns, []string{"email"}) {
		t.Errorf("unexpected expression key %+v", expression)
	}
}

func TestSplitTopLevel(t *testing.T) {
	got := splitTopLevel(`a, lower(b, c), , [d, e] `)
	want := []string{"a", "lower(b, c)", "[d, e]"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("splitTopLevel = %q, want %q", got, want)
	}
}

func TestWithoutCommentsKeepsOffsets(t *testing.T) {
	text := "SELECT 1; -- note \U0001F600\nCREATE INDEX a ON t (c); /* x\ny */ -- tail"
	stripped := withoutComments(text, "m.sql")
	if len(stripped) < 10 {
		t.Fatalf("stripped too short: %q", stripped)
	}
	if want := "SELECT 1;"; stripped[:9] != want {
		t.Errorf("stripped starts with %q", stripped[:9])
	}
	directive := "CREATE INDEX a ON t (c);\n-- +goose Down\nDROP INDEX a;"
	if got := withoutComments(directive, "m.sql"); got != "CREATE INDEX a ON t (c);\n" {
		t.Errorf("goose rollback not cut: %q", got)
	}
	inString := "x = '// not a comment'; // real"
	if got := withoutComments(inString, "m.ts"); got != "x = '// not a comment';        " {
		t.Errorf("string comment handling: %q", got)
	}
}

func TestMigrationEventsCreateAndDrop(t *testing.T) {
	source := "CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS \"Idx_A\" ON public.orders USING GIN (\"a\" gin_trgm_ops, b);\n" +
		"DROP INDEX idx_a;\n" +
		"ALTER TABLE orders ADD COLUMN token text UNIQUE;\n"
	events := migrationEvents(source, "001.sql")
	if len(events) != 3 {
		t.Fatalf("got %d events", len(events))
	}
	create := events[0].create
	if create == nil || create.Table != "public.orders" || create.Name != "idx_a" || create.Spelling != "Idx_A" ||
		!create.Unique || create.Method != "gin" || len(create.Keys) != 2 || create.Keys[0].Opclass != "gin_trgm_ops" || !create.PlainKeys {
		t.Errorf("unexpected create %+v", create)
	}
	if !reflect.DeepEqual(events[1].drop, []string{"idx_a"}) {
		t.Errorf("unexpected drop %+v", events[1])
	}
	column := events[2].create
	if column == nil || !column.Unique || !column.Constraint || column.Keys[0].Column != "token" {
		t.Errorf("unexpected column constraint %+v", events[2])
	}
}

func TestInlineSnapshotsAreNotMigrationStatements(t *testing.T) {
	const snapshot = "expect(schema).toMatchInlineSnapshot(\n`😀\nDROP INDEX real;\n" +
		"CREATE INDEX fake ON orders (id);\nCREATE TABLE other (id int UNIQUE);`\n);\n"
	const prefix = "db.run('CREATE INDEX real ON orders (id)');\n" + snapshot +
		"expect(schema).toMatchInlineSnapshot({}, 'DROP TABLE orders');\n" + "db.run("
	events := migrationEvents(prefix+"`CREATE INDEX later ON orders (id, status)`);", "registry.test.ts")
	if len(events) != 2 || events[0].create == nil || events[0].create.Name != "real" ||
		events[1].create == nil || events[1].create.Name != "later" {
		t.Fatalf("mixed events = %+v", events)
	}
	if want := jskit.Length(prefix + "`"); events[1].at != want {
		t.Fatalf("later offset = %d, want %d", events[1].at, want)
	}
}

func TestMigrationStatementsNearSnapshotText(t *testing.T) {
	for _, example := range []struct{ file, source string }{
		{"schema.sql", "-- expect(schema).toMatchInlineSnapshot()\nCREATE INDEX live ON orders (id)"},
		{"migration.spec.js", "const message = 'toMatchInlineSnapshot'; db.run('CREATE INDEX live ON orders (id)')"},
		{"migration.ts", "expect(db.run('CREATE INDEX live ON orders (id)')).toMatchInlineSnapshot('ok')"},
		{"migration.ts", "db.toMatchInlineSnapshot('CREATE INDEX live ON orders (id)')"},
		{"migration.ts", "expect(schema).toMatchInlineSnapshot(db.run('CREATE INDEX live ON orders (id)'))"},
	} {
		events := migrationEvents(example.source, example.file)
		if len(events) != 1 || events[0].create == nil || events[0].create.Name != "live" {
			t.Errorf("lost migration in %q", example.source)
		}
	}
}

func TestMigrationEventsRollbackAndOffsets(t *testing.T) {
	source := "// \U0001F600\nexports.up = (k) => k.raw('CREATE INDEX a ON t (c)');\nexports.down = (k) => k.raw('DROP INDEX a');\n"
	events := migrationEvents(source, "001.js")
	if len(events) != 1 || events[0].create == nil {
		t.Fatalf("rollback statement counted: %+v", events)
	}
	// The emoji is two UTF-16 units: the comment line is 5 units plus the newline, then `exports.up = (k) => k.raw('`.
	if want := 6 + len("exports.up = (k) => k.raw('"); events[0].at != want {
		t.Errorf("at = %d, want %d", events[0].at, want)
	}
}

func TestAddIndexAndChainEvents(t *testing.T) {
	source := "queryInterface.addIndex('Users', ['Email'], { unique: true, name: 'users_email' });\n" +
		"queryInterface.removeIndex('Users', ['Email']);\n"
	events := migrationEvents(source, "001.js")
	if len(events) != 2 {
		t.Fatalf("got %d events", len(events))
	}
	create := events[0].create
	if create.Name != "users_email" || create.Spelling != "users_email" || !create.Unique || create.Keys[0].Column != "email" {
		t.Errorf("unexpected addIndex %+v", create)
	}
	if !reflect.DeepEqual(events[1].drop, []string{"users(email)"}) {
		t.Errorf("unexpected removeIndex %+v", events[1].drop)
	}
}

func TestCompareReplayOrder(t *testing.T) {
	if compareReplayOrder("m/V2__a.sql", "m/V10__a.sql") >= 0 {
		t.Error("V2 should replay before V10")
	}
	if compareReplayOrder("m/baseline/z.sql", "m/a.sql") >= 0 {
		t.Error("baseline should replay first")
	}
}

func TestExpressionAndCoverage(t *testing.T) {
	if got := normalizeExpression(`((LOWER("Email")))`); got != "lower(email)" {
		t.Errorf("normalizeExpression = %q", got)
	}
	if got := normalizeExpression("(a) + (b)"); got != "(a)+(b)" {
		t.Errorf("normalizeExpression kept unbalanced strip: %q", got)
	}
	table := CreateTable(TableInit{Name: "User", DbName: "users"})
	table.Columns.Set("email", CreateColumn(ColumnInit{Name: "email", DbName: "email_address"}))
	table.Indexes = append(table.Indexes, CreateIndex(IndexInit{Keys: []model.SchemaIndexKey{{Column: "name"}, {Column: "email_address"}}}))
	if got := Coverage(table, "email"); got != IndexCoverageNonLeading {
		t.Errorf("Coverage = %q", got)
	}
	if got := Coverage(table, "name"); got != IndexCoverageLeading {
		t.Errorf("Coverage = %q", got)
	}
	if got := Coverage(table, "other"); got != IndexCoverageNone {
		t.Errorf("Coverage = %q", got)
	}
}

func TestFixFor(t *testing.T) {
	table := CreateTable(TableInit{Name: "Order", DbName: "public.orders", Dialect: "postgres"})
	table.Columns.Set("userId", CreateColumn(ColumnInit{Name: "userId", DbName: "user_id"}))
	fix := FixFor(table, []string{"userId"}, model.SchemaOrmPrisma)
	if fix.Name != "orders_user_id_idx" {
		t.Errorf("name = %q", fix.Name)
	}
	if fix.SQL != `CREATE INDEX CONCURRENTLY "orders_user_id_idx" ON "public"."orders" ("user_id");` {
		t.Errorf("sql = %q", fix.SQL)
	}
	if fix.Suggestion != `@@index([userId], map: "orders_user_id_idx")` {
		t.Errorf("suggestion = %q", fix.Suggestion)
	}
	mysql := CreateTable(TableInit{Name: "Order", Dialect: "mysql"})
	if got := FixFor(mysql, []string{"a", "b"}, model.SchemaOrmTypeorm).Suggestion; got != "@Index('order_a_b_idx', ['a', 'b']) on the class" {
		t.Errorf("typeorm suggestion = %q", got)
	}
	if got := FixFor(mysql, []string{"a"}, model.SchemaOrmMongoose).Suggestion; got != "orderSchema.index({ a: 1 }, { name: 'order_a_idx' })" {
		t.Errorf("mongoose suggestion = %q", got)
	}
	defer func() {
		if recover() == nil {
			t.Error("unknown ORM should panic")
		}
	}()
	FixFor(mysql, []string{"a"}, model.SchemaOrm("other"))
}

func TestMergePrimaryKeys(t *testing.T) {
	table := CreateTable(TableInit{Name: "t"})
	line := 4
	table.Indexes = []model.SchemaIndex{
		CreateIndex(IndexInit{Keys: []model.SchemaIndexKey{{Column: "a"}}, Primary: true, Line: &line}),
		CreateIndex(IndexInit{Name: "other", Keys: []model.SchemaIndexKey{{Column: "c"}}}),
		CreateIndex(IndexInit{Keys: []model.SchemaIndexKey{{Column: "b"}}, Primary: true}),
	}
	MergePrimaryKeys(table)
	if len(table.Indexes) != 2 || table.Indexes[0].Name != "other" || len(table.Indexes[1].Keys) != 2 || *table.Indexes[1].Line != 4 || !table.Indexes[1].Unique {
		t.Errorf("unexpected merge %+v", table.Indexes)
	}
}

func TestSnapshotTableEntry(t *testing.T) {
	first, second := &model.SnapshotTable{}, &model.SnapshotTable{}
	tables := jskit.NewMap[string, *model.SnapshotTable]()
	tables.Set("public.orders", first)
	tables.Set("shop.items", first)
	tables.Set("other.items", second)
	snapshot := &model.SchemaSnapshot{Tables: tables}
	if SnapshotTableEntry(snapshot, "orders", nil) != first {
		t.Error("unqualified name should match the one qualified key")
	}
	if SnapshotTableEntry(snapshot, "items", nil) != nil {
		t.Error("ambiguous name should match none")
	}
	schema := "shop"
	if SnapshotTableEntry(snapshot, "items", &schema) != first {
		t.Error("qualified lookup")
	}
	missing := "nope"
	if SnapshotTableEntry(snapshot, "orders", &missing) != nil {
		t.Error("a given schema does not fall back to other qualifiers")
	}
}

func TestValidateSnapshot(t *testing.T) {
	snapshot, err := ValidateSnapshot([]byte(`{"version":1,"dialect":"postgres","roundTrip":{"medianMs":2.5,"runs":3,"kind":"measured"},` +
		`"tables":{"public.b":{"rowEstimate":10,"indexes":[{"name":"i","keys":[{"column":"a"}],"unique":true}]},"public.a":{}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(snapshot.Tables.Keys(), []string{"public.b", "public.a"}) || snapshot.RoundTrip.Runs != 3 {
		t.Errorf("unexpected snapshot %+v", snapshot)
	}
	rejected := map[string]string{
		`[]`:            "Invalid schema snapshot: expected a JSON object.",
		`{"version":2}`: "Unsupported schema snapshot version; this tool reads version 1.",
		`{"version":1,"dialect":"sqlite","tables":{}}`:                                                      "Invalid schema snapshot: dialect must be postgres, mysql or mongo.",
		`{"version":1,"dialect":"mysql","tables":{"t":{"rowEstimate":-1}}}`:                                 `Invalid schema snapshot: table "t" rowEstimate.`,
		`{"version":1,"dialect":"mysql","tables":{"t":{"indexes":[{"keys":[1]}]}}}`:                         `Invalid schema snapshot: table "t" keys.`,
		`{"version":1,"dialect":"mysql","roundTrip":{"medianMs":1,"runs":0,"kind":"measured"},"tables":{}}`: "Invalid schema snapshot: roundTrip.runs.",
		`not json`: "Invalid schema snapshot: the file is not valid JSON.",
	}
	for input, want := range rejected {
		if _, err := ValidateSnapshot([]byte(input)); err == nil || err.Error() != want {
			t.Errorf("ValidateSnapshot(%s) error = %v, want %q", input, err, want)
		}
	}
}

func TestCurrentSnapshotParsesTheRequestSnapshotOnce(t *testing.T) {
	scan := &rule.Scan{Snapshot: []byte(`{"version":1,"dialect":"mysql","tables":{"b":{},"2":{},"1":{},"a":{}}}`)}
	first := CurrentSnapshot(scan)
	if first == nil || first.Dialect != "mysql" {
		t.Fatalf("unexpected snapshot %+v", first)
	}
	// JavaScript lists integer-like keys first, in ascending order.
	if want := []string{"1", "2", "b", "a"}; !reflect.DeepEqual(first.Tables.Keys(), want) {
		t.Errorf("table order = %q, want %q", first.Tables.Keys(), want)
	}
	if CurrentSnapshot(scan) != first {
		t.Error("the snapshot should be parsed once per scan")
	}
	if CurrentSnapshot(&rule.Scan{}) != nil {
		t.Error("a scan without a snapshot has none")
	}
}

func TestSchemaInventoryBelongsToTheProgram(t *testing.T) {
	if SchemaInventory(nil) != nil {
		t.Error("a standalone file has no inventory")
	}
	program := &rule.Program{Scan: &rule.Scan{}}
	inventory := SchemaInventory(program)
	if inventory == nil || SchemaInventory(program) != inventory {
		t.Error("the inventory is created once per program")
	}
	if SchemaInventory(&rule.Program{Scan: program.Scan}) == inventory {
		t.Error("each program has its own inventory")
	}
}
