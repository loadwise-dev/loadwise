package migrations

import "testing"

func TestPostgresChainedTransactionsRollBack(t *testing.T) {
	const timeout = "SET lock_timeout = '1s'; "
	checkVerdicts(t, []verdictCase{
		{"after a chained commit", "postgres", timeout + "BEGIN; COMMIT AND CHAIN; CREATE TABLE users (id int); ROLLBACK;\nDROP TABLE users;", []string{"2:breaking-drop"}},
		{"after a chained rollback", "postgres", timeout + "BEGIN; ROLLBACK AND CHAIN; CREATE TABLE users (id int); ROLLBACK;\nDROP TABLE users;", []string{"2:breaking-drop"}},
		{"two chained rollbacks", "postgres", timeout + "BEGIN; ROLLBACK AND CHAIN; CREATE TABLE users (id int); ROLLBACK AND CHAIN;\nDROP TABLE users; COMMIT;", []string{"2:breaking-drop"}},
		{"created before the chain", "postgres", timeout + "BEGIN; CREATE TABLE users (id int); COMMIT AND CHAIN; SELECT 1; ROLLBACK;\nDROP TABLE users;", []string{}},
		{"committed in the chain", "postgres", timeout + "BEGIN; COMMIT AND CHAIN; CREATE TABLE users (id int); COMMIT;\nDROP TABLE users;", []string{}},
	})
}

func TestMysqlParenthesizedAddNamesEveryColumn(t *testing.T) {
	const online = ", ALGORITHM=INPLACE, LOCK=NONE;"
	const missing = "not-null-without-default"
	checkVerdicts(t, []verdictCase{
		{"both columns", "mysql", "ALTER TABLE t ADD (c int NOT NULL,\nd decimal(10, 2) NOT NULL)" + online, []string{"1:" + missing, "2:" + missing}},
		{"with COLUMN", "mysql", "ALTER TABLE t ADD COLUMN (c int,\nd int NOT NULL)" + online, []string{"2:" + missing}},
		{"a default belongs to its own column", "mysql", "ALTER TABLE t ADD (c int NOT NULL,\nd int NOT NULL DEFAULT 1)" + online, []string{"1:" + missing}},
		{"a generated column", "mysql", "ALTER TABLE t ADD (c int AS (a + 1) NOT NULL,\nd int NOT NULL)" + online, []string{"2:" + missing}},
		{"a key is no column", "mysql", "ALTER TABLE t ADD (c int, KEY k (c), PRIMARY KEY (c))" + online, []string{}},
		{"an action after the list", "mysql", "ALTER TABLE t ADD (c int, d int),\nDROP COLUMN e" + online, []string{"2:breaking-drop"}},
	})
}

func TestMysqlExecutableCommentVariants(t *testing.T) {
	drop := []string{"1:breaking-drop"}
	checkVerdicts(t, []verdictCase{
		{"MariaDB", "mysql", "/*M! DROP TABLE users */;", drop},
		{"MariaDB with a version", "mysql", "/*M!100100 DROP TABLE users */;", drop},
		{"part of a statement", "mysql", "DROP TABLE users /*M! CASCADE */;", drop},
		{"lower case is an ordinary comment", "mysql", "/*m! DROP TABLE users */;", []string{}},
		{"inside a string", "mysql", "SELECT '/*M! DROP TABLE users */';", []string{}},
		// mariadb-dump starts its files with this line, whose version no server reaches.
		{"sandbox line", "mysql", "/*M!999999\\- enable the sandbox mode */\nDROP TABLE users;", []string{"2:breaking-drop"}},
		{"older sandbox line", "mysql", "/*!999999\\- enable the sandbox mode */\nDROP TABLE users;", []string{"2:breaking-drop"}},
	})
}

// MySQL cannot add a stored generated column in place, so the copy must still be reported.
func TestMysqlStoredGeneratedColumnStillReportsTheRebuild(t *testing.T) {
	checkVerdicts(t, []verdictCase{
		{"stored", "mysql", "ALTER TABLE t ADD c int AS (a + 1) STORED NOT NULL;", []string{"1:mysql-lock-unspecified"}},
		{"requested copy", "mysql", "ALTER TABLE t ADD c int AS (a + 1) STORED NOT NULL, ALGORITHM=COPY;", []string{"1:mysql-table-copy"}},
	})
}

func TestPositionsAfterANonASCIIDownSection(t *testing.T) {
	const down = "-- +goose Up\nSELECT 1;\n-- +goose Down\n-- caf\u00e9 \U0001F600\u6f22\u5b57\nDROP TABLE \"\u00e9\U0001F600\";\n-- +goose Up\n"
	for name, text := range map[string]string{"lf": down, "bom": "\uFEFF" + down} {
		migration := LoadedMigration{Text: text + "/* \u00e9\U0001F600 */ DROP TABLE `\u00fcsers`;\n"}
		migration.Framework = "sql"
		extraction, err := extractSQLText(appliedSQL(migration), "mysql", "1.sql")
		if err != nil {
			t.Fatal(err)
		}
		last := extraction.operations[len(extraction.operations)-1]
		if len(extraction.operations) != 2 || last.Kind != "drop-table" || last.SQL.value != "DROP TABLE `\u00fcsers`" || last.Line != 7 || last.Column != 11 {
			t.Errorf("%s: %d operations, %s %q at %v:%v", name, len(extraction.operations), last.Kind, last.SQL.value, last.Line, last.Column)
		}
	}
}
