package coreresource

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

func TestAcquisitionWordGuard(t *testing.T) {
	acquisitionWords := jsre.MustCompile(`open|launch|connect|getConnection|createQueryRunner|[tT]ransaction|reserve|startSession`, "")
	for _, text := range []string{
		"", "export const example = 42", "OPEN", "xransaction", "transaction", "Transaction",
		"fs.open()", "launchPersistentContext", "db.connect()", "getConnection", "createQueryRunner",
		"reserve", "startSession", "éopen", "\xffTransaction", "start\xffSession",
		"ransaction", "TRANSACTION", "xransaction\x00db.$transaction()", "𝛕ransaction", "t\xffransaction",
	} {
		if got, want := hasAcquisitionWords(text), acquisitionWords.Test(text); got != want {
			t.Errorf("hasAcquisitionWords(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestSingleStatement(t *testing.T) {
	cases := []struct {
		name             string
		text             string
		backslashEscapes bool
		kind             singleStatementKind
		statement        string
	}{
		{"plain", "BEGIN", true, statementString, "BEGIN"},
		{"terminator and spaces", "  begin;  ", true, statementString, "begin"},
		{"batch", "select 1; select 2", true, statementBatch, ""},
		{"quoted semicolon is data", "select 'a;b'", true, statementString, "select ?"},
		{"named lock keeps the call", "SELECT GET_LOCK('x', 1)", true, statementString, "SELECT GET_LOCK( ? , 1)"},
		{"unterminated quote", "select 'abc", true, unterminatedQuote, ""},
		{"enum value keeps its case", "SET autocommit = 'OFF'", true, statementString, "SET autocommit = OFF"},
		{"executable comment", "/*!40101 SET autocommit=0 */", true, statementString, "SET autocommit=0"},
		{"line comment", "-- hi\nBEGIN", true, statementString, "BEGIN"},
		{"escaped quote needs backslash mode", `select 'a\'b'`, true, statementString, "select ?"},
		{"escaped quote without backslash mode is unterminated", `select 'a\'b'`, false, unterminatedQuote, ""},
		{"stray executable comment", "select /*!50000 1 */", true, statementUndefined, ""},
		{"charset introducer is dropped before an enum value", "set autocommit = _utf8'off'", true, statementString, "set autocommit = off"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			result := singleStatement(testCase.text, testCase.backslashEscapes)
			if result.kind != testCase.kind || result.statement != testCase.statement {
				t.Fatalf("singleStatement(%q) = %+v, want kind %d statement %q", testCase.text, result, testCase.kind, testCase.statement)
			}
		})
	}
}

func TestSessionProblem(t *testing.T) {
	cases := map[string]bool{
		"BEGIN":                                  true,
		"start transaction read only":            true,
		"SET SESSION autocommit = 0":             true,
		"LOCK TABLES t WRITE":                    true,
		"SELECT GET_LOCK( ? , 1)":                true,
		"SELECT db.GET_LOCK( ? , 1)":             false,
		"SELECT 1":                               false,
		"INSERT INTO t VALUES ( ? )":             false,
		"select get_lock('a', 1), x.get_lock(1)": true,
	}
	for statement, wantProblem := range cases {
		if got := sessionProblem(statement) != ""; got != wantProblem {
			t.Errorf("sessionProblem(%q) problem = %v, want %v", statement, got, wantProblem)
		}
	}
}

func TestWithoutQuotePrefix(t *testing.T) {
	cases := map[string]string{
		"select n": "select ",
		"x _utf8":  "x ",
		"abn":      "abn",
		"a$n":      "a$n",
		"_":        "_",
		"n":        "",
		"N":        "",
		"select ":  "select ",
		"":         "",
	}
	for code, want := range cases {
		if got := withoutQuotePrefix(code); got != want {
			t.Errorf("withoutQuotePrefix(%q) = %q, want %q", code, got, want)
		}
	}
}

func TestNormalizeStatement(t *testing.T) {
	cases := map[string]string{
		"  BEGIN ;  ": "BEGIN",
		"set  transaction read only , deferrable":      "set transaction read only,deferrable",
		"BEGIN -- note\n":                              "BEGIN",
		"COMMIT /* a\nb */ ;":                          "COMMIT",
		"select\t1 ;\n":                                "select 1",
		"begin isolation level read committed ,  read": "begin isolation level read committed,read",
	}
	for text, want := range cases {
		if got := normalizeStatement(text); got != want {
			t.Errorf("normalizeStatement(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestPoolTransactionBoundary(t *testing.T) {
	cases := map[string]string{
		"BEGIN":                       "begin",
		"begin transaction":           "begin",
		"START TRANSACTION READ ONLY": "begin",
		"COMMIT":                      "commit",
		"end":                         "commit",
		"ROLLBACK":                    "rollback",
		"abort":                       "rollback",
		"commit and chain":            "ambiguous",
		"ROLLBACK TO SAVEPOINT a":     "ambiguous",
		`ROLLBACK TO "order"`:         "ambiguous",
		"set transaction read only":   "",
		"select 1":                    "",
		"begin; select 1":             "ambiguous",
		"1 + 1":                       "ambiguous",
		"BEGIN -- it's":               "ambiguous",
	}
	for text, want := range cases {
		if got := poolTransactionBoundary(text); got != want {
			t.Errorf("poolTransactionBoundary(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestPgIntegrityTransactionControl(t *testing.T) {
	cases := map[string]bool{
		"BEGIN":                       true,
		"  commit":                    true,
		"SAVEPOINT a":                 true,
		"rollback to savepoint a":     true,
		`SAVEPOINT "order"`:           true,
		` release savepoint "a""b"; `: true,
		"rollback work to\n savepoint \"row -- 2\"": true,
		`SAVEPOINT ""`:            false,
		`SAVEPOINT "broken`:       false,
		`SAVEPOINT 'order'`:       false,
		`SAVEPOINT "a"; COMMIT`:   false,
		`SELECT 'SAVEPOINT "a"'`:  false,
		`COMMIT PREPARED 'order'`: false,
		"select 1":                false,
		"BEGIN 'x'":               false,
		"COMMIT PREPARED":         false,
	}
	for text, want := range cases {
		if got := pgIntegrityTransactionControl(text); got != want {
			t.Errorf("pgIntegrityTransactionControl(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestLastPathPart(t *testing.T) {
	cases := map[string]string{
		"a/b\\c.json":   "c.json",
		"package.json":  "package.json",
		"dir/":          "",
		"":              "",
		"C:\\x\\y.json": "y.json",
	}
	for text, want := range cases {
		if got := lastPathPart(text); got != want {
			t.Errorf("lastPathPart(%q) = %q, want %q", text, got, want)
		}
	}
}
