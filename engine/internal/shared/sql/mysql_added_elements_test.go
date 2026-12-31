package sql

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func TestMysqlAddWithEmptyOrUnclosedElements(t *testing.T) {
	for script, want := range map[string]string{
		"ALTER TABLE t ADD ();":                             "",
		"ALTER TABLE t ADD (":                               "",
		"ALTER TABLE t ADD (,)":                             "",
		"ALTER TABLE t ADD (a int,)":                        "a",
		"ALTER TABLE t ADD (a int,,b int)":                  "a,b",
		"ALTER TABLE t ADD (a int":                          "a",
		"ALTER TABLE t ADD COLUMN (a int), ADD (b int)":     "a,b",
		"ALTER TABLE t ADD COLUMN (), ADD COLUMN c int,":    "c",
		"ALTER TABLE t ADD (a decimal(4,2), b enum('x,y'))": "a,b",
	} {
		columns := []string{}
		for _, statement := range parseMysqlStatements(script) {
			for _, action := range statement.Actions {
				if action.Type != model.AlterActionAddColumn {
					t.Errorf("%q: action %s", script, action.Type)
				}
				columns = append(columns, *action.Column)
			}
		}
		if got := strings.Join(columns, ","); got != want {
			t.Errorf("%q: columns %q, want %q", script, got, want)
		}
	}
}

// Broken statements never stop the reader. A plain test run reads every cut of each statement.
func FuzzMysqlReader(f *testing.F) {
	for _, statement := range []string{
		"ALTER TABLE `a`.`t` ADD COLUMN (a int NOT NULL DEFAULT 1, KEY k (a)), DROP COLUMN b, ALGORITHM=INPLACE, LOCK=NONE;",
		"ALTER ONLINE TABLE t MODIFY a INT, CHANGE a b INT, RENAME COLUMN a TO b, RENAME TO u, CONVERT TO CHARACTER SET utf8mb4;",
		"ALTER TABLE t ADD CONSTRAINT `c` PRIMARY KEY (a), ADD UNIQUE (b), DROP PRIMARY KEY, DROP INDEX IF EXISTS i;",
		"CREATE UNIQUE INDEX i ON a.t (a(10), b DESC) ALGORITHM = INPLACE LOCK = NONE;",
		"DROP INDEX `PRIMARY` ON t; DROP TABLE IF EXISTS a, b.c CASCADE; RENAME TABLE a TO b, c.d TO e.f;",
		"DELIMITER $$\nCREATE PROCEDURE p() BEGIN SELECT 1; END$$\nDELIMITER ;\n",
		"UPDATE t SET a = 'it''s \\' x' WHERE id = 1; DELETE FROM t -- note\n; INSERT INTO t VALUES (1), (2) # note\n;",
		"/*!40101 SET NAMES utf8 */; CREATE TABLE t (a INT) SELECT * FROM u; TRUNCATE t; SET lock_wait_timeout = 5;",
	} {
		for end := range len(statement) + 1 {
			f.Add(statement[:end])
			f.Add(statement[end:])
		}
	}
	f.Fuzz(func(t *testing.T, script string) { parseMysqlStatements(script) })
}
