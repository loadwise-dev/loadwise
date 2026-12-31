package migrations

import (
	"slices"
	"testing"
)

func TestSqlServerDrops(t *testing.T) {
	const drop = "breaking-drop"
	checkVerdicts(t, []verdictCase{
		{"a table", "sqlserver", "DROP TABLE [dbo].[Users];", []string{"1:" + drop}},
		{"every table of the list", "sqlserver", "DROP TABLE IF EXISTS dbo.a, b", []string{"1:" + drop, "1:" + drop}},
		{"a column", "sqlserver", "ALTER TABLE dbo.Users DROP COLUMN [Name];", []string{"1:" + drop}},
		{"columns next to constraints", "sqlserver", "ALTER TABLE t DROP CONSTRAINT df, COLUMN a, b", []string{"1:" + drop, "1:" + drop}},
		{"only constraints", "sqlserver", "ALTER TABLE t DROP CONSTRAINT df;\nALTER TABLE t DROP df2 WITH (ONLINE = ON), CONSTRAINT IF EXISTS df3;", []string{}},
		{"after an ALTER without a semicolon", "sqlserver", "ALTER TABLE t ADD x int NULL\nALTER TABLE t DROP COLUMN y\nDROP TABLE u", []string{"2:" + drop, "3:" + drop}},
		{"after a CREATE without a semicolon", "sqlserver", "CREATE TABLE n (id int)\nALTER TABLE t DROP COLUMN y\nALTER TABLE n DROP COLUMN id", []string{"2:" + drop}},
		{"idempotent script", "sqlserver", "IF OBJECT_ID('dbo.t') IS NOT NULL\nBEGIN\n  DROP TABLE dbo.t\nEND\nGO", []string{"3:" + drop}},
		{"a database", "sqlserver", "DROP DATABASE IF EXISTS shop;", []string{"1:" + drop}},
		{"settings of the database", "sqlserver", "DROP DATABASE SCOPED CREDENTIAL c;\nDROP DATABASE ENCRYPTION KEY;\nDROP DATABASE AUDIT SPECIFICATION s;", []string{}},
		{"a table of this migration", "sqlserver", "CREATE TABLE dbo.t (x int, y int);\nALTER TABLE dbo.t DROP COLUMN y;\nDROP TABLE dbo.t;", []string{}},
		{"a copy made by SELECT INTO", "sqlserver", "SELECT * INTO dbo.backup_t FROM dbo.t WHERE a = 'x'\nINSERT INTO dbo.u SELECT * FROM dbo.backup_t\nDROP TABLE dbo.backup_t", []string{}},
		{"INSERT INTO creates nothing", "sqlserver", "INSERT INTO dbo.u SELECT * FROM dbo.t\nDROP TABLE dbo.u", []string{"2:" + drop}},
		{"the old table after a rename", "sqlserver", "EXEC sp_rename 'dbo.t', 't_old';\nCREATE TABLE dbo.t (id int);\nDROP TABLE dbo.t_old;", []string{}},
		{"temporary tables", "sqlserver", "DROP TABLE #a, [#b];\nIF OBJECT_ID('tempdb..#c') IS NOT NULL DROP TABLE #c\nDROP TABLE tempdb..#d", []string{}},
		{"other objects", "sqlserver", "DROP INDEX ix ON t;\nDROP VIEW v;\nALTER TABLE t ALTER COLUMN c DROP NOT FOR REPLICATION;", []string{}},
		{"text, comments and later code", "sqlserver", "PRINT 'DROP TABLE a' -- DROP TABLE b\n/* DROP TABLE c */\nGO\nCREATE PROCEDURE p AS\nDROP TABLE d", []string{}},
	})
}

func TestSqlServerTruncate(t *testing.T) {
	const drop = "breaking-drop"
	checkVerdicts(t, []verdictCase{
		{"a table", "sqlserver", "TRUNCATE TABLE [dbo].[Users];", []string{"1:" + drop}},
		{"behind another statement", "sqlserver", "PRINT 'x'\nTRUNCATE TABLE a\nTRUNCATE TABLE b WITH (PARTITIONS (2, 4 TO 6))", []string{"2:" + drop, "3:" + drop}},
		{"inside a committed transaction", "sqlserver", "BEGIN TRAN;\nTRUNCATE TABLE a;\nCOMMIT;", []string{"2:" + drop}},
		{"temporary tables", "sqlserver", "TRUNCATE TABLE #a;\nTRUNCATE TABLE [#b];\nTRUNCATE TABLE tempdb..#c;", []string{}},
		{"tables of this migration", "sqlserver", "CREATE TABLE dbo.a (id int);\nTRUNCATE TABLE dbo.a;\nSELECT * INTO dbo.b FROM dbo.c;\nTRUNCATE TABLE dbo.b;", []string{}},
	})
}

func TestSqlServerRollbackUndoesDrops(t *testing.T) {
	const drop = "breaking-drop"
	const changes = "TRUNCATE TABLE a;\nDROP TABLE b;\nALTER TABLE c DROP COLUMN d;\n"
	reported := []string{"2:" + drop, "3:" + drop, "4:" + drop}
	checkVerdicts(t, []verdictCase{
		{"transaction", "sqlserver", "BEGIN TRANSACTION;\n" + changes + "ROLLBACK TRANSACTION;", []string{}},
		{"named transaction", "sqlserver", "BEGIN TRAN dry;\n" + changes + "ROLLBACK TRAN dry;", []string{}},
		{"savepoint", "sqlserver", "BEGIN TRAN; DROP TABLE z; SAVE TRAN s;\n" + changes + "ROLLBACK TRAN s;\nCOMMIT;", []string{"1:" + drop}},
		{"IF EXISTS is no branch", "sqlserver", "BEGIN TRAN;\nDROP TABLE IF EXISTS b;\nROLLBACK;", []string{}},
		{"only the index of it stays", "sqlserver", "BEGIN TRAN;\nCREATE INDEX i ON b (c);\nDROP TABLE b;\nROLLBACK;", []string{"2:sqlserver-offline-index"}},

		{"no transaction", "sqlserver", "PRINT 'x';\n" + changes + "ROLLBACK;", reported},
		{"after the commit", "sqlserver", "BEGIN TRAN;\n" + changes + "COMMIT;\nROLLBACK;", reported},
		{"conditional rollback", "sqlserver", "BEGIN TRAN;\n" + changes + "IF @@ERROR <> 0\nBEGIN\nPRINT 'x';\nROLLBACK;\nEND;\nCOMMIT;", reported},
		{"conditional commit", "sqlserver", "BEGIN TRAN;\n" + changes + "IF @ok = 1 COMMIT;\nROLLBACK;", reported},
		{"commit before a PRINT", "sqlserver", "BEGIN TRAN;\n" + changes + "COMMIT\nPRINT 'x'\nROLLBACK;", reported},
		{"in CATCH", "sqlserver", "BEGIN TRAN; BEGIN TRY;\n" + changes + "END TRY\nBEGIN CATCH\nROLLBACK;\nEND CATCH\nCOMMIT;", reported},
		{"unknown name", "sqlserver", "BEGIN TRAN;\n" + changes + "ROLLBACK TRAN @name;", reported},
		{"DROP DATABASE", "sqlserver", "DROP DATABASE d;\nBEGIN TRAN;\nROLLBACK;", []string{"1:" + drop}},
	})
	requirePostgresParser(t)
	// The rollback of a code migration may be in a branch of the code.
	code := "import { MigrationInterface, QueryRunner } from 'typeorm';\nexport class A1 implements MigrationInterface {\n  async up(queryRunner: QueryRunner) {\n" +
		"    await queryRunner.query(`BEGIN TRAN; DROP TABLE b;`);\n    if (this.dry) await queryRunner.query(`ROLLBACK`);\n  }\n  async down() {}\n}\n"
	if got := checkFolder(t, "sqlserver", map[string]string{"1.ts": code}); !slices.Equal(got, []string{"4:" + drop}) {
		t.Errorf("code migration: got %q", got)
	}
}

func TestSqlServerTableRebuildIsContextual(t *testing.T) {
	// Prisma changes an identity or a primary key this way.
	const rebuild = `BEGIN TRANSACTION;
CREATE TABLE [dbo].[_prisma_new_User] ([id] INT NOT NULL);
IF EXISTS(SELECT * FROM [dbo].[User])
    EXEC('INSERT INTO [dbo].[_prisma_new_User] ([id]) SELECT [id] FROM [dbo].[User] WITH (holdlock tablockx)');
DROP TABLE [dbo].[User];
`
	reasons := func(script string) []any {
		extracted, err := extractSQLText(script, "sqlserver", "1.sql")
		if err != nil {
			t.Fatal(err)
		}
		annotateUnit(extracted.operations, false, "sqlserver")
		found := []any{}
		for _, finding := range checkSqlServerUnit(&unit{framework: "sql", dialect: "sqlserver", operations: extracted.operations}) {
			reason, _ := finding.Get("contextualReason")
			found = append(found, reason)
		}
		return found
	}
	for _, rename := range []string{
		"EXEC SP_RENAME N'dbo._prisma_new_User', N'User';", "EXECUTE sys.sp_rename @objname = N'[dbo].[_prisma_new_User]', @newname = 'User', @objtype = 'OBJECT'",
		"GO\nsp_rename '_prisma_new_User', 'User'",
	} {
		if got := reasons(rebuild + rename); !slices.Equal(got, []any{swappedTableReason}) {
			t.Errorf("%s: got %q", rename, got)
		}
	}
	for _, other := range []string{"", "EXEC sp_rename 'dbo.Old', 'User';", "EXEC sp_rename 'dbo._prisma_new_User', 'Account';"} {
		if got := reasons(rebuild + other); !slices.Equal(got, []any{nil}) {
			t.Errorf("%s: got %q", other, got)
		}
	}
}

func TestDroppedDatabasesAndMysqlTruncate(t *testing.T) {
	const drop = "1:breaking-drop"
	checkVerdicts(t, []verdictCase{
		{"PostgreSQL database", "postgres", "DROP DATABASE IF EXISTS shop;", []string{drop}},
		{"MySQL database", "mysql", "DROP DATABASE shop;", []string{drop}},
		{"MySQL schema", "mysql", "DROP /* old */ SCHEMA IF EXISTS `shop`;", []string{drop}},
		{"creating one", "mysql", "CREATE DATABASE shop;", []string{}},
		{"MySQL truncate", "mysql", "TRUNCATE TABLE users;", []string{drop}},
		{"without TABLE", "mysql", "TRUNCATE app.users;", []string{drop}},
		{"a table of this migration", "mysql", "CREATE TABLE users (id int);\nTRUNCATE users;", []string{}},
		{"the function", "mysql", "UPDATE users SET a = TRUNCATE(a, 2);", []string{}},
	})
}
