package ormormloop

import "testing"

func TestDirectoryOf(t *testing.T) {
	cases := map[string]string{
		"/repo/src/file.ts": "/repo/src",
		"/file.ts":          "/",
		"c:/repo/file.ts":   "c:/repo",
		"c:/file.ts":        "c:/",
		"c:/":               "c:/",
		"file.ts":           ".",
	}
	for input, want := range cases {
		if got := directoryOf(input); got != want {
			t.Errorf("directoryOf(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestSqlPatterns(t *testing.T) {
	writes := []string{"INSERT INTO t", "  update t set a = 1", "WITH x AS (select 1) UPDATE t SET a = 1", "merge into t"}
	for _, statement := range writes {
		if !writeSql.Test(statement) {
			t.Errorf("writeSql should match %q", statement)
		}
	}
	if writeSql.Test("select * from t") {
		t.Error("writeSql must not match a select")
	}
	if !nonBatchableSql.Test("  BEGIN") || nonBatchableSql.Test("select 1") {
		t.Error("nonBatchableSql mismatch")
	}
	if !mysqlListPlaceholder.Test("select * from t where id in (?)") || !mysqlListPlaceholder.Test("insert into t values ?") ||
		mysqlListPlaceholder.Test("select * from t where id = ?") {
		t.Error("mysqlListPlaceholder mismatch")
	}
	if !listOperand.Test("where id = any (") || listOperand.Test("where id = ") {
		t.Error("listOperand mismatch")
	}
	if !rowChangingSql.Test(" DELETE from t") || rowChangingSql.Test("select 1") {
		t.Error("rowChangingSql mismatch")
	}
	if !simpleColumn.Test("t.id") || !simpleColumn.Test("*") || simpleColumn.Test("count(*)") {
		t.Error("simpleColumn mismatch")
	}
	if !whereBeforeTail.Test("select * from t WHERE  ") || whereBeforeTail.Test("select * from t") {
		t.Error("whereBeforeTail mismatch")
	}
	if !optionalSemicolon.Test("") || !optionalSemicolon.Test(";") || optionalSemicolon.Test("; x") {
		t.Error("optionalSemicolon mismatch")
	}
}

func TestCandidateNames(t *testing.T) {
	for _, name := range []string{"getMany", "findOrCreate", "findAll", "lean", "insertOne", "whereIn", "from", "send", "query", "select"} {
		if !isCandidateName(name) {
			t.Errorf("%q should be a candidate", name)
		}
	}
	if isCandidateName("map") || isCandidateName("") {
		t.Error("unrelated names must not be candidates")
	}
}

func TestWriteAdviceFor(t *testing.T) {
	if writeAdviceFor("Mongoose Model", "create") != documentInsertAdvice || writeAdviceFor("MongoDB", "insertOne") != documentInsertAdvice {
		t.Error("document inserts use the insertMany advice")
	}
	if writeAdviceFor("mysql2", "execute") != mysqlPreparedWriteAdvice {
		t.Error("prepared mysql2 execute has its own advice")
	}
	if writeAdviceFor("mysql2", "query") != writeAdvice["mysql2"] {
		t.Error("mysql2 query uses the table advice")
	}
	if writeAdviceFor("Unknown", "save") != defaultWriteAdvice {
		t.Error("unknown owners use the default advice")
	}
	want := "Write the rows in one statement where the per-row values allow it (for example `insertMany(docs)`, or `bulkWrite(operations)` with `insertOne` steps); keep per-row hooks, ordering and transaction."
	if documentInsertAdvice != want {
		t.Errorf("documentInsertAdvice = %q", documentInsertAdvice)
	}
}
