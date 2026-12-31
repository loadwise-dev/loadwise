package sql

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func actionTypes(actions []model.AlterAction) []model.AlterActionType {
	types := []model.AlterActionType{}
	for _, action := range actions {
		types = append(types, action.Type)
	}
	return types
}

func TestMysqlRecognizesQuotedTableNamesAndShortKeys(t *testing.T) {
	statement := parseMysqlStatements(`ALTER TABLE "orders" ADD UNIQUE (a), ADD UNIQUE idx (b), ADD CONSTRAINT orders_pk PRIMARY KEY(id)`)[0]
	want := []model.AlterActionType{model.AlterActionAddIndex, model.AlterActionAddIndex, model.AlterActionAddConstraint}
	if statement.Table != "orders" || !reflect.DeepEqual(actionTypes(statement.Actions), want) || !statement.Actions[2].PrimaryKey {
		t.Fatalf("got %+v", statement.RecognizedStatement)
	}
}

func TestMysqlAlterTableSubCommands(t *testing.T) {
	statement := parseMysqlStatements("ALTER TABLE `db`.`t` ADD COLUMN a INT NOT NULL, DROP COLUMN b, MODIFY c BIGINT, CHANGE d e INT, " +
		"RENAME COLUMN f TO g, ADD INDEX i (a), DROP PRIMARY KEY, CONVERT TO CHARACTER SET utf8mb4, ALGORITHM=COPY, LOCK=SHARED")[0]
	want := []model.AlterActionType{
		model.AlterActionAddColumn, model.AlterActionDropColumn, model.AlterActionModifyColumn, model.AlterActionChangeColumn,
		model.AlterActionRenameColumn, model.AlterActionAddIndex, model.AlterActionDropPrimaryKey, model.AlterActionConvertCharset,
	}
	if statement.Table != "t" || *statement.Schema != "db" || !reflect.DeepEqual(actionTypes(statement.Actions), want) {
		t.Fatalf("got %+v", statement.RecognizedStatement)
	}
	if !statement.Actions[0].NotNull || statement.Actions[0].HasDefault || *statement.Actions[3].NewName != "e" {
		t.Errorf("actions: %+v", statement.Actions)
	}
	if *statement.Algorithm != "COPY" || *statement.Lock != "SHARED" {
		t.Errorf("options: %+v", statement.RecognizedStatement)
	}
}

func TestMysqlQuotedKeywordsRemainColumnNames(t *testing.T) {
	statement := parseMysqlStatements("ALTER TABLE `add` ADD `key` INT NOT NULL, DROP `primary`, ADD `algorithm` TEXT COMMENT 'DEFAULT', DROP `drop`")[0]
	columns := []string{}
	for _, action := range statement.Actions {
		columns = append(columns, string(action.Type)+" "+*action.Column)
	}
	want := []string{"add-column key", "drop-column primary", "add-column algorithm", "drop-column drop"}
	if !reflect.DeepEqual(columns, want) || statement.Algorithm != nil {
		t.Fatalf("got %q, %+v", columns, statement.RecognizedStatement)
	}
}

func TestMysqlDropIndexIdentifiersNeverBecomeOptions(t *testing.T) {
	statements := parseMysqlStatements(";;DROP INDEX algorithm ON lock ALGORITHM=INPLACE LOCK=NONE;;;")
	if len(statements) != 1 || statements[0].Kind != model.StatementKindDropIndex || *statements[0].Algorithm != "INPLACE" || *statements[0].Lock != "NONE" {
		t.Fatalf("got %+v", statements)
	}
	plain := parseMysqlStatements("DROP INDEX algorithm ON users;")[0]
	if plain.Kind != model.StatementKindDropIndex || plain.Algorithm != nil {
		t.Errorf("got %+v", plain.RecognizedStatement)
	}
}

func TestMysqlCreateIndexDropAndRenameTable(t *testing.T) {
	statements := parseMysqlStatements("CREATE UNIQUE INDEX i ON t (a) ALGORITHM=INPLACE LOCK=NONE;\n" +
		"DROP TABLE IF EXISTS a, `b`;\nDROP INDEX i ON t;\nRENAME TABLE a TO b, c TO d;")
	create, drop, rename := statements[0], statements[1], statements[3]
	if create.Kind != model.StatementKindCreateIndex || create.Table != "t" || !create.Unique || *create.Algorithm != "INPLACE" || *create.Lock != "NONE" {
		t.Errorf("create: %+v", create.RecognizedStatement)
	}
	if drop.Kind != model.StatementKindDropTable || len(drop.Tables) != 2 || drop.Tables[0].Table != "a" || drop.Tables[1].Table != "b" {
		t.Errorf("drop: %+v", drop.RecognizedStatement)
	}
	if statements[2].Kind != model.StatementKindDropIndex {
		t.Errorf("drop index: %+v", statements[2].RecognizedStatement)
	}
	if rename.Kind != model.StatementKindRenameTable || rename.Renames[0].To.Table != "b" || rename.Renames[1].To.Table != "d" || rename.Line != 4 {
		t.Errorf("rename: %+v line %d", rename.RecognizedStatement, rename.Line)
	}
}

func TestMysqlCommentsAndQuotesHideSemicolons(t *testing.T) {
	statements := parseMysqlStatements("# note; here\nSELECT ';' /* ; */ , `a;b`; -- x;\nDROP TABLE t; SELECT \"it\\\";s\";")
	if len(statements) != 3 || statements[0].Kind != model.StatementKindOther || statements[1].Kind != model.StatementKindDropTable ||
		statements[2].Kind != model.StatementKindOther || statements[0].Line != 2 {
		t.Fatalf("got %+v", statements)
	}
}

func TestMysqlDelimiterProceduresStayOneStatement(t *testing.T) {
	script, err := os.ReadFile("../../../../test/performance/fixtures/sql/mysql-procedure.sql")
	if err != nil {
		t.Fatal(err)
	}
	statements := parseMysqlStatements(strings.ReplaceAll(string(script), "\r\n", "\n"))
	if len(statements) != 2 || statements[0].Kind != model.StatementKindOther || !strings.HasPrefix(statements[0].Text, "CREATE PROCEDURE bump") ||
		statements[0].Line != 3 || statements[1].Kind != model.StatementKindAlterTable || statements[1].Line != 9 || *statements[1].Lock != "NONE" {
		t.Fatalf("got %+v", statements)
	}
}

func TestMysqlSkipsIfExistsBeforeNames(t *testing.T) {
	statement := parseMysqlStatements("ALTER TABLE IF EXISTS t DROP COLUMN IF EXISTS a, ADD COLUMN IF NOT EXISTS b INT NOT NULL, " +
		"MODIFY COLUMN IF EXISTS c INT, CHANGE IF EXISTS d e INT, DROP INDEX IF EXISTS i, RENAME COLUMN IF EXISTS f TO g")[0]
	got := []string{}
	for _, action := range statement.Actions {
		target := action.Column
		if target == nil {
			target = action.Index
		}
		newName := ""
		if action.NewName != nil {
			newName = " " + *action.NewName
		}
		got = append(got, string(action.Type)+" "+*target+newName)
	}
	want := []string{"drop-column a", "add-column b", "modify-column c", "change-column d e", "drop-index i", "rename-column f g"}
	if statement.Table != "t" || !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q", got)
	}
	if index := parseMysqlStatements("CREATE INDEX IF NOT EXISTS idx ON t (a)")[0].Index; *index != "idx" {
		t.Errorf("create index: %q", *index)
	}
	if index := parseMysqlStatements("DROP INDEX IF EXISTS idx ON t")[0].Index; *index != "idx" {
		t.Errorf("drop index: %q", *index)
	}
	if tables := parseMysqlStatements("DROP TABLE IF EXISTS a, b")[0].Tables; len(tables) != 2 || tables[0].Table != "a" || tables[1].Table != "b" {
		t.Errorf("drop table: %+v", tables)
	}
}

func TestMysqlAlterActionsCarryTheirOwnStart(t *testing.T) {
	script := "ALTER TABLE t\n  DROP COLUMN a,\n  MODIFY b INT"
	starts := []string{}
	for _, action := range parseMysqlStatements(script)[0].Actions {
		starts = append(starts, script[*action.Start:*action.Start+6])
	}
	if !reflect.DeepEqual(starts, []string{"DROP C", "MODIFY"}) {
		t.Fatalf("got %q", starts)
	}
}

func TestMysqlIncompleteStatementsAreOther(t *testing.T) {
	for _, script := range []string{"ALTER VIEW v AS SELECT 1", "ALTER TABLE", "CREATE TABLE t (a INT)"} {
		if kind := parseMysqlStatements(script)[0].Kind; kind != model.StatementKindOther {
			t.Errorf("%q: %s", script, kind)
		}
	}
}
