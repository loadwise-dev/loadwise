package requestframework

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func parseStatements(source string) []*ast.Node {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/probe.ts", Path: "/probe.ts"}, source, core.ScriptKindTS)
	return file.Statements.Nodes
}

// firstExpression is the expression of the first statement, which must be an expression statement.
func firstExpression(t *testing.T, source string) *ast.Node {
	t.Helper()
	statements := parseStatements(source)
	if len(statements) == 0 || !ast.IsExpressionStatement(statements[0]) {
		t.Fatalf("expected an expression statement in %q", source)
	}
	return statements[0].Expression()
}

func TestJoinPaths(t *testing.T) {
	cases := []struct {
		segments []string
		want     string
	}{
		{nil, "/"},
		{[]string{""}, "/"},
		{[]string{"/"}, "/"},
		{[]string{"", "webhooks"}, "/webhooks"},
		{[]string{"/api/", "/v1//", "stripe"}, "/api/v1/stripe"},
		{[]string{"a//b", "///", "c/"}, "/a//b/c"},
		{[]string{"///", "/"}, "/"},
		{[]string{"//api//", "///", "/hooks//event////"}, "/api/hooks//event"},
	}
	for _, testCase := range cases {
		if got := JoinPaths(testCase.segments...); got != testCase.want {
			t.Errorf("JoinPaths(%q) = %q, want %q", testCase.segments, got, testCase.want)
		}
	}
}

func TestStaticSqlText(t *testing.T) {
	cases := []struct {
		source string
		text   string
		ok     bool
	}{
		{"('select 1');", "select 1", true},
		{"`select * from t`;", "select * from t", true},
		{"`select ${a} from t where id = ${b}`;", "select  ?  from t where id =  ? ", true},
		{"`${a}`;", " ? ", true},
		{"query;", "", false},
		{"'' as string;", "", true},
	}
	for _, testCase := range cases {
		text, ok := StaticSqlText(firstExpression(t, testCase.source))
		if text != testCase.text || ok != testCase.ok {
			t.Errorf("StaticSqlText(%q) = (%q, %v), want (%q, %v)", testCase.source, text, ok, testCase.text, testCase.ok)
		}
	}
	if _, ok := StaticSqlText(nil); ok {
		t.Error("StaticSqlText(nil) must be undefined")
	}
}

func TestReturnsWhenClaimEmpty(t *testing.T) {
	allRows := ClaimBinding{Name: "claimed"}
	firstRow := ClaimBinding{Name: "claimed", FirstRow: true}
	cases := []struct {
		source string
		claim  ClaimBinding
		want   bool
	}{
		{"if (!claimed.length) return;", allRows, true},
		{"if (claimed.length === 0) { log(); throw new Error('x'); }", allRows, true},
		{"if (claimed.length == 0) return;", allRows, true},
		{"if (claimed.length < 1) return;", allRows, true},
		{"if (claimed.length < 2) return;", allRows, false},
		{"if (!claimed[0]) return;", allRows, true},
		{"if (!claimed) return;", allRows, false},
		{"if (!claimed) return;", firstRow, true},
		{"if (!claimed.length) return;", firstRow, false},
		{"if (!claimed.length) { log(); } ", allRows, false},
		{"if (!claimed.length) return; else other();", allRows, false},
		{"if (!other.length) return;", allRows, false},
		{"if (claimed.length === 1) return;", allRows, false},
		{"if (claimed.length === 0) {}", allRows, false},
		{"claimed.length;", allRows, false},
	}
	for _, testCase := range cases {
		statement := parseStatements(testCase.source)[0]
		if got := ReturnsWhenClaimEmpty(statement, testCase.claim); got != testCase.want {
			t.Errorf("ReturnsWhenClaimEmpty(%q, %+v) = %v, want %v", testCase.source, testCase.claim, got, testCase.want)
		}
	}
}

func TestWrittenProperties(t *testing.T) {
	properties := WrittenProperties(firstExpression(t, "({ $set: { balance: next, 'owner': who }, version, [dynamic]: 1, ...rest });"))
	if len(properties) != 4 {
		t.Fatalf("expected 4 written properties, got %d", len(properties))
	}
	for index, want := range []string{"balance", "owner", "version"} {
		if properties[index].Name().Text() != want {
			t.Errorf("written property %d is not %q", index, want)
		}
	}
	if got := WrittenProperties(firstExpression(t, "wallet;")); got != nil {
		t.Errorf("a non-literal writes nothing, got %d", len(got))
	}
}

func TestSavedEntityArguments(t *testing.T) {
	call := firstExpression(t, "repository.save(wallet, [ledger, (entry)], other as Entity);")
	arguments := SavedEntityArguments(call)
	if len(arguments) != 4 {
		t.Fatalf("expected 4 saved entities, got %d", len(arguments))
	}
	for index, want := range []string{"wallet", "ledger", "entry", "other"} {
		if !ast.IsIdentifier(arguments[index]) || arguments[index].Text() != want {
			t.Errorf("saved entity %d is not %q", index, want)
		}
	}
}

func TestMemberCallAndPropertyAccessCallee(t *testing.T) {
	call := firstExpression(t, "(a.b!)(1);")
	result := MemberCall(call)
	if result == nil || result.Call != call || result.Callee.Name().Text() != "b" {
		t.Errorf("MemberCall should see through outer expressions of the callee")
	}
	if callee := PropertyAccessCallee(call); callee == nil || callee != result.Callee {
		t.Errorf("PropertyAccessCallee should agree with MemberCall")
	}
	if MemberCall(firstExpression(t, "plain(1);")) != nil {
		t.Errorf("a call of a bare name is not a member call")
	}
	if MemberCall(firstExpression(t, "a.b;")) != nil {
		t.Errorf("a property access is not a call")
	}
}

func TestSameOptionalPath(t *testing.T) {
	first, second, firstAgain := "/a", "/b", "/a"
	if !sameOptionalPath(nil, nil) || !sameOptionalPath(&first, &firstAgain) {
		t.Error("equal values must match")
	}
	if sameOptionalPath(nil, &first) || sameOptionalPath(&first, nil) || sameOptionalPath(&first, &second) {
		t.Error("different values must not match")
	}
}
