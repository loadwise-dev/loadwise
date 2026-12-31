package migrations

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf16"

	"github.com/loadwise-dev/loadwise/engine/internal/pgquery"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// checkFolder checks the files of a migrations folder and returns `line:rule` for each finding.
func checkFolder(t *testing.T, dialect string, files map[string]string) []string {
	t.Helper()
	contents := map[string]string{}
	for name, text := range files {
		contents["/project/migrations/"+name] = text
	}
	fileSystem := vfstest.FromMap(contents, false)
	discovery, err := Discover(fileSystem, "/project", dialect)
	if err != nil {
		t.Fatal(err)
	}
	loaded, _, err := LoadMigrations(fileSystem, discovery.Files, "/project", nil)
	if err != nil {
		t.Fatal(err)
	}
	findings, _, err := CheckMigrations(loaded, nil)
	if err != nil {
		t.Fatal(err)
	}
	found := []string{}
	for _, finding := range findings {
		found = append(found, jsNumber(findingNumber(finding, "line"))+":"+strings.TrimPrefix(finding.RuleID(), "migration-"))
	}
	return found
}

type verdictCase struct {
	name    string
	dialect string
	sql     string
	want    []string
}

func checkVerdicts(t *testing.T, cases []verdictCase) {
	t.Helper()
	requirePostgresParser(t)
	for _, test := range cases {
		if got := checkFolder(t, test.dialect, map[string]string{"1.sql": test.sql}); !slices.Equal(got, test.want) {
			t.Errorf("%s: got %q, want %q", test.name, got, test.want)
		}
	}
}

func TestMysqlTableIdentityUsesTheWholeName(t *testing.T) {
	checkVerdicts(t, []verdictCase{
		{"a name with a hyphen is not its first word", "mysql", "CREATE TABLE `users-new` (id int);\nDROP TABLE `users`;", []string{"2:breaking-drop"}},
		{"the hyphenated table is new", "mysql", "CREATE TABLE `users-new` (id int);\nALTER TABLE `users-new` ADD x int;", []string{}},
		{"another schema has its own table", "mysql", "CREATE TABLE archive.users LIKE app.users;\nDROP TABLE app.users;", []string{"2:breaking-drop"}},
		{"the same schema", "mysql", "CREATE TABLE IF NOT EXISTS a.b (id int);\nCREATE TABLE app.users (id int);\nDROP TABLE APP.Users;", []string{}},
		{"a comment inside CREATE TABLE", "mysql", "CREATE /* new */ TABLE t (id int);\nALTER TABLE t ADD x int;", []string{}},
		{"a rename into another schema", "mysql", "CREATE TABLE tmp.users (id int);\nRENAME TABLE tmp.users TO app.users;\nDROP TABLE app.users;", []string{}},
	})
}

func TestMysqlStatementsThatAreSafeAsWritten(t *testing.T) {
	checkVerdicts(t, []verdictCase{
		{"a temporary table", "mysql", "DROP TEMPORARY TABLE scratch;", []string{}},
		{"replacing the primary key in place", "mysql", "ALTER TABLE t DROP PRIMARY KEY, ADD PRIMARY KEY (a, b);", []string{"1:mysql-lock-unspecified"}},
		{"only dropping it copies", "mysql", "ALTER TABLE t DROP PRIMARY KEY;", []string{"1:mysql-table-copy"}},
		{"a generated column needs no default", "mysql", "ALTER TABLE t ADD c int AS (a + 1) STORED NOT NULL, ALGORITHM=INPLACE, LOCK=NONE;", []string{}},
		{"a later generated column proves nothing", "mysql", "ALTER TABLE t ADD c int NOT NULL, ADD d int AS (a + 1), ALGORITHM=INPLACE, LOCK=NONE;", []string{"1:not-null-without-default"}},
	})
}

// PostgreSQL 18 gave these answers: relfilenode after ALTER COLUMN TYPE, and the lock mode in pg_locks.
func TestPostgresVerdictsMatchTheServer(t *testing.T) {
	const timeout = "SET lock_timeout = '1s';\n"
	change := func(from string, to string) string {
		return timeout + "CREATE TABLE IF NOT EXISTS t (c " + from + ");\nALTER TABLE t ALTER COLUMN c TYPE " + to + ";"
	}
	rewrite := []string{"3:column-type-rewrite"}
	checkVerdicts(t, []verdictCase{
		{"longer array elements", "postgres", change("varchar(10)[]", "varchar(20)[]"), rewrite},
		{"array element type", "postgres", change("varchar[]", "text[]"), rewrite},
		{"numeric array", "postgres", change("numeric(10,2)[]", "numeric(12,2)[]"), rewrite},
		{"unbounded array elements", "postgres", change("varchar(10)[]", "varchar[]"), []string{}},
		{"more timestamp digits", "postgres", change("timestamp(3)", "timestamp(6)"), []string{}},
		{"default timestamp digits", "postgres", change("timestamptz(3)", "timestamptz"), []string{}},
		{"fewer timestamp digits", "postgres", change("timestamp", "timestamp(3)"), rewrite},
		{"adding a time zone", "postgres", change("timestamp(3)", "timestamptz(3)"), rewrite},
		{"cidr to inet", "postgres", change("cidr", "inet"), []string{}},
		{"inet to cidr", "postgres", change("inet", "cidr"), rewrite},
		{"settings that hold up no query", "postgres", "ALTER TABLE t ALTER a SET STATISTICS 10;\nALTER TABLE t SET (fillfactor = 70);\nALTER TABLE t CLUSTER ON i;", []string{}},
		{"user_catalog_table locks", "postgres", "ALTER TABLE t SET (user_catalog_table = true);", []string{"1:missing-lock-timeout"}},
		{"storage locks", "postgres", "ALTER TABLE t ALTER a SET STORAGE external;", []string{"1:missing-lock-timeout"}},
	})
}

func TestPostgresRollbackForgetsCreatedTables(t *testing.T) {
	const timeout = "SET lock_timeout = '1s'; "
	checkVerdicts(t, []verdictCase{
		{"transaction", "postgres", timeout + "BEGIN; CREATE TABLE users (id int); ROLLBACK;\nDROP TABLE users;", []string{"2:breaking-drop"}},
		{"savepoint", "postgres", timeout + "BEGIN; SAVEPOINT a; CREATE TABLE users (id int); ROLLBACK TO a;\nDROP TABLE users; COMMIT;", []string{"2:breaking-drop"}},
		{"commit", "postgres", timeout + "BEGIN; CREATE TABLE users (id int); COMMIT;\nDROP TABLE users;", []string{}},
		{"select into creates", "postgres", timeout + "SELECT * INTO copied FROM users;\nCREATE INDEX i ON copied (id);", []string{}},
	})
}

func TestSqlServerFindsCreatesBehindOtherStatements(t *testing.T) {
	const offline = "sqlserver-offline-index"
	checkVerdicts(t, []verdictCase{
		{"no semicolon after ALTER", "sqlserver", "ALTER TABLE dbo.users ADD x int NULL\nCREATE INDEX ix ON dbo.users (x)", []string{"2:" + offline}},
		{"idempotent script", "sqlserver", "IF NOT EXISTS (SELECT 1 FROM sys.indexes WHERE name = 'ix')\nBEGIN\n  CREATE INDEX ix ON dbo.users (x)\nEND\nGO", []string{"3:" + offline}},
		{"online for this index", "sqlserver", "PRINT 'x'\nCREATE INDEX ix ON dbo.users (x) WITH (ONLINE = ON)", []string{}},
		{"online for a later statement", "sqlserver", "PRINT 'x'\nCREATE INDEX ix ON dbo.users (x)\nALTER INDEX b ON dbo.users REBUILD WITH (ONLINE = ON)", []string{"2:" + offline}},
		{"new table on the same path", "sqlserver", "IF OBJECT_ID('t') IS NULL\nBEGIN\n  CREATE TABLE t (x int)\n  CREATE INDEX ix ON t (x)\nEND", []string{}},
		{"new table on the other path", "sqlserver", "IF OBJECT_ID('t') IS NULL\n  CREATE TABLE t (x int)\nELSE\n  CREATE INDEX ix ON t (x)", []string{"4:" + offline}},
		{"new table after DECLARE", "sqlserver", "DECLARE @a int = 1\nCREATE TABLE t (x int)\nCREATE INDEX ix ON t (x)", []string{}},
		{"text and comments", "sqlserver", "EXEC ('CREATE INDEX a ON t (x)')\n/* /* */ CREATE INDEX b ON t (x) */ -- CREATE INDEX c ON t (x)\nPRINT '\nCREATE INDEX d ON t (x)'", []string{}},
	})
}

func TestRollbackScriptsAreNotForwardMigrations(t *testing.T) {
	requirePostgresParser(t)
	const forward = "SET lock_timeout = '1s';\nALTER TABLE a ADD b int;\n"
	const backward = "ALTER TABLE a DROP COLUMN b;\n"
	for name, test := range map[string]struct {
		files map[string]string
		want  []string
	}{
		"pair of files":        {map[string]string{"1_b.up.sql": forward, "1_b.down.sql": backward}, []string{}},
		"folder per migration": {map[string]string{"1/up.sql": forward, "1/down.sql": backward}, []string{}},
		"down without its up":  {map[string]string{"1_step_down.sql": backward}, []string{"1:breaking-drop", "1:missing-lock-timeout"}},
		"goose section":        {map[string]string{"1.sql": "-- +goose Up\n" + forward + "-- +goose Down\n" + backward}, []string{}},
		"dbmate section":       {map[string]string{"1.sql": "-- migrate:down\n" + backward + "-- migrate:up\n" + forward + backward}, []string{"6:breaking-drop"}},
	} {
		if got := checkFolder(t, "postgres", test.files); !slices.Equal(got, test.want) {
			t.Errorf("%s: got %q, want %q", name, got, test.want)
		}
	}
}

func TestUTF16ScriptsAreChecked(t *testing.T) {
	encode := func(text string, bigEndian bool) string {
		var encoded strings.Builder
		for _, unit := range utf16.Encode([]rune("\uFEFF" + text)) {
			if bigEndian {
				encoded.WriteByte(byte(unit >> 8))
			}
			encoded.WriteByte(byte(unit))
			if !bigEndian {
				encoded.WriteByte(byte(unit >> 8))
			}
		}
		return encoded.String()
	}
	for _, bigEndian := range []bool{false, true} {
		index := encode("-- é\r\nCREATE INDEX ix ON users (a);", bigEndian)
		if got := checkFolder(t, "sqlserver", map[string]string{"1.sql": index}); !slices.Equal(got, []string{"2:sqlserver-offline-index"}) {
			t.Errorf("SQL Server, big endian %v: got %q", bigEndian, got)
		}
		drop := encode("DROP TABLE users;", bigEndian)
		if got := checkFolder(t, "mysql", map[string]string{"1.sql": drop}); !slices.Equal(got, []string{"1:breaking-drop"}) {
			t.Errorf("MySQL, big endian %v: got %q", bigEndian, got)
		}
	}
}

func TestDrizzleJSONConfigNamesItsFolder(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{
		"/project/drizzle.config.json": "\uFEFF{ \"dialect\": \"mysql\", \"out\": \"./db/out\" }",
		"/project/db/out/0000_a.sql":   "DROP TABLE users;",
	}, false)
	discovery, err := Discover(fileSystem, "/project", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(discovery.Files) != 1 || discovery.Files[0].Framework != "drizzle" || discovery.Files[0].Dialect != "mysql" {
		t.Fatalf("got %+v", discovery.Files)
	}
}

func requirePostgresParser(t *testing.T) {
	t.Helper()
	if err := pgquery.Load(); err != nil {
		t.Skip("libpg-query.wasm is not embedded: run node scripts/go-engine/build.mjs first")
	}
}
