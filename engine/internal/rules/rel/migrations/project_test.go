package migrations

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/pgquery"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func projectFindings(t *testing.T, files map[string]string) []string {
	t.Helper()
	findings, err := checkProjectMigrations(vfstest.FromMap(files, false), "/p")
	if err != nil {
		t.Fatal(err)
	}
	described := []string{}
	for _, finding := range findings {
		described = append(described, finding.File()+" "+finding.RuleID())
	}
	return described
}

func TestProjectMigrationsSkipReviewedAndBaselinedFindings(t *testing.T) {
	if err := pgquery.Load(); err != nil {
		t.Skip("libpg-query.wasm is not embedded: run node scripts/go-engine/build.mjs first")
	}
	files := map[string]string{
		"/p/package.json":           `{"dependencies":{"pg":"^8.0.0"}}`,
		"/p/db/migrations/2_b.sql":  "SET lock_timeout = '5s';\n-- loadwise-reviewed migration-breaking-drop -- unused since v2\nALTER TABLE users DROP COLUMN old;\n",
		"/p/db/migrations/10_c.sql": "SET lock_timeout = '5s';\r\nALTER TABLE users DROP COLUMN legacy;\r\n",
		"/p/db/migrations/1_a.sql":  "ALTER TABLE users DROP COLUMN legacy;\n",
		"/p/db/migrations/x.d.ts":   "export {};",
	}
	want := []string{
		"db/migrations/1_a.sql migration-breaking-drop", "db/migrations/1_a.sql migration-missing-lock-timeout",
		"db/migrations/10_c.sql migration-breaking-drop",
	}
	if got := projectFindings(t, files); !slices.Equal(got, want) {
		t.Fatalf("findings %q, want %q", got, want)
	}
	files["/p/"+defaultBaselineName] = `{"version":1,"files":{"db/migrations/1_a.sql":"` + hashMigration(files["/p/db/migrations/1_a.sql"]) + `"}}`
	if got := projectFindings(t, files); !slices.Equal(got, want[2:]) {
		t.Fatalf("with a baseline: findings %q, want %q", got, want[2:])
	}
}

func TestProjectColumnRewriteUsesPriorMigrationType(t *testing.T) {
	if err := pgquery.Load(); err != nil {
		t.Skip("libpg-query.wasm is not embedded: run node scripts/go-engine/build.mjs first")
	}
	const change = "SET lock_timeout = '5s'; ALTER TABLE orders ALTER COLUMN label TYPE "
	files := map[string]string{
		"/p/package.json":               `{"dependencies":{"pg":"^8.0.0"}}`,
		"/p/db/migrations/1_create.sql": "CREATE TABLE orders (label varchar(20));",
		"/p/db/migrations/2_widen.sql":  change + "varchar(80);",
		"/p/db/migrations/3_reduce.sql": change + "varchar(40);",
		"/p/db/migrations/4_using.sql":  change + "text USING lower(label);",
	}
	want := []string{
		"db/migrations/3_reduce.sql migration-column-type-rewrite",
		"db/migrations/4_using.sql migration-column-type-rewrite",
	}
	if got := projectFindings(t, files); !slices.Equal(got, want) {
		t.Fatalf("column changes: got %q, want %q", got, want)
	}
}

func TestProjectMigrationsWithoutADialectFail(t *testing.T) {
	files := map[string]string{"/p/package.json": `{}`, "/p/migrations/001.sql": "SELECT 1;"}
	_, err := checkProjectMigrations(vfstest.FromMap(files, false), "/p")
	var failure *CLIError
	if !errors.As(err, &failure) {
		t.Errorf("error %v, want the command line error", err)
	}
}

// TestProjectMigrationsReadConfigsAndCodeFiles expects what the JavaScript checkProjectMigrations reported for the
// same project: the Drizzle config's out folder and dialect (the only dialect hint), the Knex and Sequelize
// configured folders, a TypeORM migrations folder, a module without an up function, and a `//` review comment.
func TestProjectMigrationsReadConfigsAndCodeFiles(t *testing.T) {
	if err := pgquery.Load(); err != nil {
		t.Skip("libpg-query.wasm is not embedded: run node scripts/go-engine/build.mjs first")
	}
	files := map[string]string{
		"/p/package.json":                                  "{}",
		"/p/drizzle.config.ts":                             "import { defineConfig } from 'drizzle-kit';\nexport default defineConfig({ out: './db/drizzle', dialect: 'postgresql', schema: './src/schema.ts' });\n",
		"/p/db/drizzle/0000_init.sql":                      "ALTER TABLE users DROP COLUMN legacy;\n",
		"/p/knexfile.js":                                   "const path = require('path');\nmodule.exports = {\n  development: { client: 'pg', migrations: { directory: path.join(__dirname, 'db', 'knex') } },\n  production: { migrations: { directory: './db/knex' } },\n};\n",
		"/p/db/knex/20260101_add.js":                       "exports.up = async function (knex) {\n  await knex.schema.alterTable('users', (t) => {\n    t.dropColumn('nickname');\n    t.index(['email']);\n  });\n  // loadwise-reviewed migration-breaking-drop -- unused since v2\n  await knex.schema.alterTable('orders', (t) => t.dropColumn('note'));\n  await knex.raw('ALTER TABLE \"ünï\" ADD COLUMN \"é\" int NOT NULL');\n};\nexports.down = async function () {};\n",
		"/p/db/knex/20260102_noup.js":                      "module.exports = {};\n",
		"/p/.sequelizerc":                                  "const path = require('path');\nmodule.exports = { 'migrations-path': path.resolve('db', 'seq') };\n",
		"/p/db/seq/20260101-x.js":                          "module.exports = {\n  async up(queryInterface, Sequelize) {\n    await queryInterface.addColumn('users', 'age', { type: Sequelize.INTEGER, allowNull: false });\n    await queryInterface.removeColumn('users', 'legacy2');\n    await queryInterface.addIndex('users', ['age']);\n  },\n  async down() {},\n};\n",
		"/p/src/migrations/1700000000000-AddOrderIndex.ts": "import { MigrationInterface, QueryRunner } from 'typeorm';\n\nexport class AddOrderIndex1700000000000 implements MigrationInterface {\n  public async up(queryRunner: QueryRunner): Promise<void> {\n    await queryRunner.query(`CREATE INDEX CONCURRENTLY \"orders_store_idx\" ON \"orders\" (\"store_id\")`);\n  }\n}\n",
	}
	findings, err := checkProjectMigrations(vfstest.FromMap(files, false), "/p")
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, finding := range findings {
		line, _ := finding.Get("line")
		column, _ := finding.Get("column")
		got = append(got, fmt.Sprintf("%s:%v:%v %s", finding.File(), line, column, finding.RuleID()))
	}
	want := []string{
		"db/drizzle/0000_init.sql:1:31 migration-breaking-drop",
		"db/drizzle/0000_init.sql:1:31 migration-missing-lock-timeout",
		"db/knex/20260101_add.js:3:5 migration-breaking-drop",
		"db/knex/20260101_add.js:3:5 migration-missing-lock-timeout",
		"db/knex/20260101_add.js:4:5 migration-index-not-concurrent",
		"db/knex/20260101_add.js:8:48 migration-not-null-without-default",
		"db/seq/20260101-x.js:3:11 migration-not-null-without-default",
		"db/seq/20260101-x.js:3:11 migration-missing-lock-timeout",
		"db/seq/20260101-x.js:4:11 migration-breaking-drop",
		"db/seq/20260101-x.js:5:11 migration-index-not-concurrent",
		"src/migrations/1700000000000-AddOrderIndex.ts:5:30 migration-concurrent-in-transaction",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("findings\n%q\nwant\n%q", got, want)
	}
}

// TestHelperBudgetTruncatesLikeNode expects what the JavaScript extractCodeFile and checkProjectMigrations returned
// for helpers that expand past maxHelperWork: 4880 operations, all placed at the first expanded call, and one
// finding. checkProjectMigrations drops the "Skipped some helper calls" note; only `loadwise rel migrations` prints it.
func TestHelperBudgetTruncatesLikeNode(t *testing.T) {
	if err := pgquery.Load(); err != nil {
		t.Skip("libpg-query.wasm is not embedded: run node scripts/go-engine/build.mjs first")
	}
	repeat := func(line string) string { return strings.TrimSuffix(strings.Repeat(line+"\n", 40), "\n") }
	text := "async function third(knex) {\n" + repeat("  await knex.raw('ALTER TABLE orders ADD COLUMN note text');") +
		"\n}\nasync function second(knex) {\n" + repeat("  await third(knex);") +
		"\n}\nasync function first(knex) {\n" + repeat("  await second(knex);") +
		"\n}\nexports.up = async function (knex) {\n" + repeat("  await first(knex);") + "\n};\n"
	extraction, err := extractCodeFile(text, "migrations/001_m.js", "postgres")
	if err != nil {
		t.Fatal(err)
	}
	if extraction.framework != "knex" || !extraction.helpersTruncated || len(extraction.units) != 1 || !extraction.units[0].inTransaction {
		t.Fatalf("framework %q truncated %v units %d", extraction.framework, extraction.helpersTruncated, len(extraction.units))
	}
	operations := extraction.units[0].operations
	if len(operations) != 4880 {
		t.Fatalf("%d operations, want 4880", len(operations))
	}
	for _, operation := range operations {
		if operation.Line != 128 || operation.Column != 9 || operation.Kind != "add-column" {
			t.Fatalf("operation %s at %v:%v, want add-column at 128:9", operation.Kind, operation.Line, operation.Column)
		}
	}
	findings, err := checkProjectMigrations(vfstest.FromMap(map[string]string{
		"/p/package.json":        `{"dependencies":{"pg":"^8.0.0","knex":"^3.0.0"}}`,
		"/p/migrations/001_m.js": text,
	}, false), "/p")
	if err != nil {
		t.Fatal(err)
	}
	got := []string{}
	for _, finding := range findings {
		line, _ := finding.Get("line")
		column, _ := finding.Get("column")
		got = append(got, fmt.Sprintf("%s:%v:%v %s", finding.File(), line, column, finding.RuleID()))
	}
	if want := []string{"migrations/001_m.js:128:9 migration-missing-lock-timeout"}; !slices.Equal(got, want) {
		t.Fatalf("findings %q, want %q", got, want)
	}
}

func TestPrismaProviderSetsTheDialect(t *testing.T) {
	files, err := discoverMigrations(vfstest.FromMap(map[string]string{
		"/p/package.json":                              `{"prisma":{"schema":"db/schema.prisma"}}`,
		"/p/db/migrations/migration_lock.toml":         "provider = \"mysql\"\n",
		"/p/db/migrations/20240101_init/migration.sql": "SELECT 1;",
	}, false), "/p")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || files[0].Framework != "prisma" || files[0].Dialect != "mysql" {
		t.Fatalf("files %+v, want one prisma mysql migration", files)
	}
}

// A finding is contextual when the rule says so, not only when a comment or the baseline does: the parser cannot see
// the interpolated table, so checkProjectMigrations leaves the finding out.
func TestProjectMigrationsLeaveOutFindingsContextualByRule(t *testing.T) {
	if err := pgquery.Load(); err != nil {
		t.Skip("libpg-query.wasm is not embedded: run node scripts/go-engine/build.mjs first")
	}
	files := map[string]string{
		"/p/package.json": `{"dependencies":{"pg":"^8.0.0"}}`,
		"/p/migrations/001-drop.ts": "export class Drop implements MigrationInterface {\n  async up(queryRunner: QueryRunner) {\n" +
			"    await queryRunner.query(\"SET lock_timeout = '5s'\");\n" +
			"    await queryRunner.query(`ALTER TABLE ${process.env.TABLE} DROP COLUMN legacy`);\n" +
			"    await queryRunner.query('ALTER TABLE users DROP COLUMN legacy');\n  }\n}\n",
	}
	want := []string{"migrations/001-drop.ts migration-breaking-drop"}
	if got := projectFindings(t, files); !slices.Equal(got, want) {
		t.Fatalf("findings %q, want %q", got, want)
	}
}

// The search for a driver stops at the temporary folder, so a stray package.json there decides nothing.
func TestPackageHintsStopAtTheTemporaryFolder(t *testing.T) {
	for _, name := range []string{"TEMP", "TMP", "TMPDIR"} {
		t.Setenv(name, "/scratch")
	}
	files := map[string]string{
		"/scratch/package.json":           `{"dependencies":{"pg":"^8.0.0"}}`,
		"/scratch/app/package.json":       `{}`,
		"/scratch/app/migrations/001.sql": "SELECT 1;",
	}
	_, err := checkProjectMigrations(vfstest.FromMap(files, false), "/scratch/app")
	var failure *CLIError
	if !errors.As(err, &failure) {
		t.Errorf("error %v, want the command line error", err)
	}
}

func TestRelativePathFollowsThePlatform(t *testing.T) {
	for _, expected := range []struct {
		windows  bool
		from, to string
		want     string
		ok       bool
	}{
		{false, "/repo/App", "/repo/app/x.sql", "../app/x.sql", true},
		{false, "/tmp/base", "/home/me/x.sql", "../../home/me/x.sql", true},
		{false, "/repo", "/", "..", true},
		{false, "/", "/repo", "repo", true},
		{true, "C:/Repo", "c:/repo/x.sql", "x.sql", true},
		{true, "C:/repo", "D:/repo/x.sql", "", false},
	} {
		if got, ok := relativePathOn(expected.windows, expected.from, expected.to); got != expected.want || ok != expected.ok {
			t.Errorf("%+v: got %q %v", expected, got, ok)
		}
	}
}
