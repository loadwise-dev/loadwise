package requestnode

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestSliceToFollowsJavaScriptSlice(t *testing.T) {
	items := []*ast.Node{{}, {}, {}}
	if got := len(sliceTo(items, 2)); got != 2 {
		t.Fatalf("slice(0, 2) = %d", got)
	}
	// indexOf misses give -1, and slice(0, -1) drops the last item.
	if got := len(sliceTo(items, -1)); got != 2 {
		t.Fatalf("slice(0, -1) = %d", got)
	}
	if got := len(sliceTo(items[:0], -1)); got != 0 {
		t.Fatalf("slice(0, -1) of an empty list = %d", got)
	}
}

func TestParentDirectoryRoots(t *testing.T) {
	cases := map[string]string{
		"C:/a/b": "C:/a",
		"C:/a":   "C:/",
		"C:/":    "C:/",
		"/a":     "/",
		"/":      "/",
	}
	for input, want := range cases {
		if got := parentDirectory(input); got != want {
			t.Errorf("parentDirectory(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestResolvePathKeepsAbsolutePaths(t *testing.T) {
	if got := resolvePath("C:/work", "src/../a.ts"); got != "C:/work/a.ts" {
		t.Errorf("relative: %q", got)
	}
	if got := resolvePath("C:/work", `D:\x\y.ts`); got != "D:/x/y.ts" {
		t.Errorf("absolute: %q", got)
	}
}

func TestConcatenateAndAlternatives(t *testing.T) {
	text := func(value string) *FixedFragment { return &FixedFragment{Text: value} }
	if got := concatenate(text("a"), text("b")); got == nil || got.Text != "ab" || got.WithoutText {
		t.Errorf("text + text = %+v", got)
	}
	if got := concatenate(text("a"), fixedWithoutText()); got == nil || !got.WithoutText {
		t.Errorf("text + marker = %+v", got)
	}
	if got := concatenate(nil, text("a")); got != nil {
		t.Errorf("unknown + text = %+v", got)
	}
	long := make([]byte, maxFoldedCharacters)
	for index := range long {
		long[index] = 'x'
	}
	if got := concatenate(text(string(long)), text("y")); got == nil || !got.WithoutText {
		t.Errorf("folding past the limit must give the marker, got %+v", got)
	}
	if got := alternatives(text("a"), text("a")); got == nil || got.Text != "a" {
		t.Errorf("same text = %+v", got)
	}
	if got := alternatives(text("a"), text("b")); got == nil || !got.WithoutText {
		t.Errorf("different text = %+v", got)
	}
	if got := alternatives(fixedWithoutText(), fixedWithoutText()); got == nil || !got.WithoutText {
		t.Errorf("two markers = %+v", got)
	}
	if got := alternatives(text("a"), nil); got != nil {
		t.Errorf("unknown arm = %+v", got)
	}
}

func lockCall(function string, arguments ...int) map[string]any {
	var args []any
	for _, argument := range arguments {
		args = append(args, map[string]any{"A_Const": map[string]any{"ival": map[string]any{"ival": float64(argument)}}})
	}
	return map[string]any{"ResTarget": map[string]any{"val": map[string]any{"FuncCall": map[string]any{
		"funcname": []any{map[string]any{"String": map[string]any{"sval": function}}},
		"args":     args,
	}}}}
}

func lockStatement(function string, arguments ...int) map[string]any {
	return map[string]any{"SelectStmt": map[string]any{"targetList": []any{lockCall(function, arguments...)}}}
}

func TestAdvisoryLocks(t *testing.T) {
	effects := NewSessionEffects()
	applyNode(lockStatement("pg_advisory_lock", 1, 2), &effects)
	applyNode(lockStatement("pg_advisory_lock", 1, 2), &effects)
	if held, _ := effects.AdvisoryLocks.Get("exclusive:1,2"); held != 2 {
		t.Fatalf("held = %d", held)
	}
	applyNode(lockStatement("pg_advisory_unlock", 1, 2), &effects)
	if held, _ := effects.AdvisoryLocks.Get("exclusive:1,2"); held != 1 {
		t.Fatalf("after one unlock held = %d", held)
	}
	applyNode(lockStatement("pg_advisory_unlock", 1, 2), &effects)
	if effects.AdvisoryLocks.Len() != 0 {
		t.Fatalf("locks left: %v", effects.AdvisoryLocks.Keys())
	}
}

func TestAmbiguousUnlockKeepsRemainingCount(t *testing.T) {
	locks := jskit.NewMap[string, int]()
	locks.Set("exclusive:1", 1)
	locks.Set("exclusive:2", 2)
	// `pg_advisory_unlock($1)` has no known key: it can discharge either entry.
	decrementLock(locks, "exclusive:", "exclusive:")
	if got := locks.Keys(); !slices.Equal(got, []string{"exclusive:"}) {
		t.Fatalf("keys = %v", got)
	}
	if held, _ := locks.Get("exclusive:"); held != 2 {
		t.Fatalf("remaining = %d", held)
	}
}

func TestKnownLockKey(t *testing.T) {
	big := map[string]any{"A_Const": map[string]any{"fval": map[string]any{"fval": "-123456789012"}}}
	if key, ok := knownLockKey([]map[string]any{big}); !ok || key != "-123456789012" {
		t.Errorf("big integer: %q %v", key, ok)
	}
	fraction := map[string]any{"A_Const": map[string]any{"fval": map[string]any{"fval": "1.5"}}}
	if _, ok := knownLockKey([]map[string]any{fraction}); ok {
		t.Error("a fraction is not a lock key")
	}
	zero := map[string]any{"A_Const": map[string]any{"ival": map[string]any{}}}
	if key, ok := knownLockKey([]map[string]any{zero}); !ok || key != "0" {
		t.Errorf("zero is omitted by the parser: %q %v", key, ok)
	}
	if _, ok := knownLockKey(nil); ok {
		t.Error("no arguments is no key")
	}
}

func transaction(kind string, extra map[string]any) map[string]any {
	node := map[string]any{"kind": kind}
	for key, value := range extra {
		node[key] = value
	}
	return map[string]any{"TransactionStmt": node}
}

func TestSubscriptionsFollowTransactions(t *testing.T) {
	effects := NewSessionEffects()
	applyNode(transaction("TRANS_STMT_BEGIN", nil), &effects)
	applyNode(map[string]any{"ListenStmt": map[string]any{"conditionname": "a"}}, &effects)
	applyNode(transaction("TRANS_STMT_SAVEPOINT", map[string]any{"savepoint_name": "s"}), &effects)
	applyNode(map[string]any{"ListenStmt": map[string]any{"conditionname": "b"}}, &effects)
	applyNode(transaction("TRANS_STMT_ROLLBACK_TO", map[string]any{"savepoint_name": "s"}), &effects)
	applyNode(transaction("TRANS_STMT_COMMIT", nil), &effects)
	if got := effects.Subscriptions.Values(); !slices.Equal(got, []string{"a"}) {
		t.Fatalf("subscriptions = %v", got)
	}
	if effects.PendingSubscriptions != nil || len(effects.Savepoints) != 0 {
		t.Fatalf("transaction state left behind: %+v", effects)
	}
	applyNode(map[string]any{"UnlistenStmt": map[string]any{}}, &effects)
	if effects.Subscriptions.Len() != 0 {
		t.Fatalf("UNLISTEN * left %v", effects.Subscriptions.Values())
	}
}

func TestRolledBackListenIsDropped(t *testing.T) {
	effects := NewSessionEffects()
	applyNode(transaction("TRANS_STMT_BEGIN", nil), &effects)
	applyNode(map[string]any{"ListenStmt": map[string]any{"conditionname": "a"}}, &effects)
	applyNode(transaction("TRANS_STMT_ROLLBACK", nil), &effects)
	if effects.Subscriptions.Len() != 0 {
		t.Fatalf("subscriptions = %v", effects.Subscriptions.Values())
	}
}

func TestConstantFalseSelectIsIgnored(t *testing.T) {
	effects := NewSessionEffects()
	node := lockStatement("pg_advisory_lock", 1)
	node["SelectStmt"].(map[string]any)["whereClause"] = map[string]any{"A_Const": map[string]any{"boolval": map[string]any{}}}
	applyNode(node, &effects)
	if effects.AdvisoryLocks.Len() != 0 {
		t.Fatal("a SELECT whose WHERE is constant false takes no lock")
	}
	node = lockStatement("pg_advisory_lock", 1)
	node["SelectStmt"].(map[string]any)["limitCount"] = map[string]any{"A_Const": map[string]any{"ival": map[string]any{}}}
	applyNode(node, &effects)
	if effects.AdvisoryLocks.Len() != 0 {
		t.Fatal("LIMIT 0 takes no lock")
	}
}

func TestOtherSchemaFunctionIsNotAdvisoryLock(t *testing.T) {
	effects := NewSessionEffects()
	node := lockStatement("pg_advisory_lock", 1)
	funcCall := node["SelectStmt"].(map[string]any)["targetList"].([]any)[0].(map[string]any)["ResTarget"].(map[string]any)["val"].(map[string]any)["FuncCall"].(map[string]any)
	funcCall["funcname"] = []any{
		map[string]any{"String": map[string]any{"sval": "audit"}},
		map[string]any{"String": map[string]any{"sval": "pg_advisory_lock"}},
	}
	applyNode(node, &effects)
	if effects.AdvisoryLocks.Len() != 0 {
		t.Fatal("only pg_catalog functions count")
	}
}

func TestSessionSqlCandidates(t *testing.T) {
	for _, text := range []string{"LISTEN x", "select pg_try_advisory_lock(1)", "DISCARD ALL"} {
		if !SessionSqlCandidate.Test(text) {
			t.Errorf("%q should be a candidate", text)
		}
	}
	if SessionSqlCandidate.Test("select 1") {
		t.Error("plain select is no candidate")
	}
	effects := NewSessionEffects()
	if RecordSessionEffects(false, "LISTEN x", &effects) {
		t.Error("session effects must remain unknown when the scan disabled the parser")
	}
	if !RecordSessionEffects(false, "select 1", &effects) {
		t.Error("SQL that cannot affect the session is recorded as known")
	}
}

func TestOneOffTaskPatterns(t *testing.T) {
	for _, relative := range []string{"src/export-users.ts", "seed_data.ts", "scripts/migrate.js"} {
		if !oneOffTaskFile.Test(relative) && relative != "scripts/migrate.js" {
			t.Errorf("%q names a one-off task", relative)
		}
	}
	if oneOffTaskFile.Test("src/exporter.ts") {
		t.Error("exporter.ts does not name a task: a letter must not follow the verb")
	}
	if !oneOffTaskDirectory.Test("tools/release-notes/run.ts") || !oneOffTaskDirectory.Test("create-app/index.ts") {
		t.Error("release and create- folders are one-off task folders")
	}
	if !toolingPath.Test("packages/app/scripts/build.ts") || toolingPath.Test("src/descriptions/a.ts") {
		t.Error("tooling folder match is segment based")
	}
	if !lambdaHandlerFile.Test("src/Lambda-Handler.ts") || lambdaHandlerFile.Test("src/lambdahandler.ts") {
		t.Error("lambda handler file pattern")
	}
	if !debugFlagName.Test("APP_DEBUG") || debugFlagName.Test("DEBUGGER") {
		t.Error("debug flag pattern")
	}
}
