package request

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func optionProgram(t *testing.T, source string) (*ast.SourceFile, *checker.Checker) {
	t.Helper()
	const filename = "/options.ts"
	fs := vfstest.FromMap(map[string]string{filename: source}, true)
	options := &core.CompilerOptions{NoLib: core.TSTrue, StrictNullChecks: core.TSTrue}
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config:         tsoptions.NewParsedCommandLine(options, []string{filename}, tspath.ComparePathsOptions{CurrentDirectory: "/"}),
		Host:           compiler.NewCompilerHost("/", fs, "/", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	tracked := &rule.Program{TS: program, Checker: typeChecker, Options: options, FS: fs, Scan: &rule.Scan{FS: fs}}
	t.Cleanup(tracked.Track())
	return program.GetSourceFile(filename), typeChecker
}

func TestPessimisticModes(t *testing.T) {
	file, typeChecker := optionProgram(t, `
		declare const guarded: 'pessimistic_read' | 'for_no_key_update';
		declare const mixed: 'optimistic' | 'pessimistic_write';
		declare const widened: string;
		modes('pessimistic_read', ('pessimistic_write' as const),
			'pessimistic_partial_write', 'pessimistic_write_or_fail', `+"`for_no_key_update`"+`,
			guarded, mixed, widened, 'PESSIMISTIC_READ', 'for_key_share', 'pessimistic_write ', 1);
	`)
	statements := tsx.Statements(file.AsNode())
	arguments := tsx.Arguments(statements[len(statements)-1].Expression())
	want := []bool{true, true, true, true, true, true, false, false, false, false, false, false}
	if len(arguments) != len(want) || IsPessimisticMode(nil, typeChecker) {
		t.Fatal("unexpected argument count or missing mode accepted")
	}
	for i, argument := range arguments {
		if got := IsPessimisticMode(argument, typeChecker); got != want[i] {
			t.Errorf("mode %s returned %v, want %v", tsx.Text(file, argument), got, want[i])
		}
	}
}

func TestActiveOptionsFromType(t *testing.T) {
	file, typeChecker := optionProgram(t, `
		class Options { transaction: object }
		declare const all: { lockMode: string; lock: {mode: 'pessimistic_read'} | {mode: 'pessimistic_write'}; transaction: object };
		declare const uncertain: { transaction?: object; lock: {mode?: 'pessimistic_read'}; lockMode: string | null };
		declare const mixed: { transaction: any; lock: {mode: 'optimistic' | 'pessimistic_read'}; lockMode: unknown };
		declare const instance: Options;
		inspect(all, uncertain, mixed, instance);
	`)
	statements := tsx.Statements(file.AsNode())
	for i, argument := range tsx.Arguments(statements[len(statements)-1].Expression()) {
		var want []string
		if i == 0 {
			want = []string{"transaction", "lock", "lockMode"}
		}
		if got := activeOptions(argument, typeChecker).Values(); !slices.Equal(got, want) {
			t.Errorf("%s active keys = %v, want %v", argument.Text(), got, want)
		}
	}
}

func TestGuardHistory(t *testing.T) {
	file, _ := optionProgram(t, `
		outside();
		function outer() {
			beforeNestedFunction();
			function inner() {
				first(); second();
				if (condition) {
					third(); fourth();
					use(options);
					tooLate();
				}
				alsoTooLate();
			}
		}
	`)
	for _, node := range tsx.Preorder(file) {
		if !ast.IsIdentifier(node) || node.Text() != "options" {
			continue
		}
		var got []string
		for _, statement := range guardHistory(node) {
			got = append(got, tsx.Text(file, statement))
		}
		want := []string{"first();", "second();", "third();", "fourth();"}
		if !slices.Equal(got, want) {
			t.Errorf("guard history = %v, want %v", got, want)
		}
		return
	}
	t.Fatal("missing options argument")
}

func TestGuardStateIntersection(t *testing.T) {
	original := &guardState{active: jskit.NewSet("lockMode", "transaction", "lock"), lockSymbol: &ast.Symbol{}}
	revised := cloneGuardState(original)
	revised.active.Delete("transaction")
	revised.active.Delete("lockMode")
	revised.active.Add("lockMode")
	common := intersectGuardStates(original, revised)
	if !slices.Equal(common.active.Values(), []string{"lockMode", "lock"}) || common.lockSymbol != original.lockSymbol {
		t.Errorf("intersection lost key order or shared binding: %v", common)
	}
	revised.lockSymbol = &ast.Symbol{}
	if intersectGuardStates(original, revised).lockSymbol != nil {
		t.Error("different lock bindings must not survive intersection")
	}
	if !original.active.Has("transaction") {
		t.Error("clone modified original")
	}
}

func TestProvenNonMutatingCall(t *testing.T) {
	file, typeChecker := optionProgram(t, `
		((value) => value.lock)(options);
		((value) => () => value.lock++)(options);
		((value = {}) => value)(options);
		(({lock}) => lock)(options);
		((value) => value.lock++)(options);
		((value) => --value.lock)(options);
		((value) => delete value.lock)(options);
		((value) => value.lock ??= lock)(options);
		((value) => other(value))(options);
		((value) => new Other(value))(options);
		((value) => tag`+"`text`"+`)(options);
	`)
	for i, statement := range file.Statements.Nodes {
		want := i < 2
		if got := isProvenNonMutatingCall(statement.Expression(), typeChecker); got != want {
			t.Errorf("%s non-mutating = %v, want %v", tsx.Text(file, statement), got, want)
		}
	}
}

func TestHasTransactionOption(t *testing.T) {
	file, typeChecker := optionProgram(t, `
		declare const transaction: object;
		declare const condition: boolean;
		declare const key: string;
		function guarded(value: unknown) { return value; }
		function unguarded(value: unknown) { return value; }
		function inline() {
			guarded({transaction});
			unguarded({transaction: null, lock: {mode: 'optimistic'}});
			guarded({lock: {mode: 'pessimistic_read'}});
		}
		function capture() {
			let options = {transaction};
			const alias = options;
			options = {};
			delete options.transaction;
			guarded(alias);
			delete alias.transaction;
			unguarded(alias);
		}
		function lockWrites() {
			const lock = {mode: 'pessimistic_read'};
			lock.mode = 'optimistic';
			const options = {lock};
			unguarded(options);
			lock.mode = 'pessimistic_write';
			guarded(options);
			const earlier = options.lock;
			options.lock = {mode: 'for_no_key_update'};
			earlier.mode = 'optimistic';
			guarded(options);
			options[key] = false;
			unguarded(options);
		}
		function branches() {
			const options = {};
			if (condition) options.transaction = transaction;
			unguarded(options);
			if (condition) options.transaction = transaction; else return;
			guarded(options);
			for (;;) { delete options.transaction; break; }
			unguarded(options);
			try { options.transaction = transaction; } catch { throw 0; }
			guarded(options);
			try {} finally { delete options.transaction; }
			unguarded(options);
		}
		function merge() {
			const options = {};
			Object.assign(options, {transaction: null}, {transaction});
			guarded(options);
			((value) => value.transaction)(options);
			guarded(options);
			unknownCall(options);
			unguarded(options);
		}
		function conditionalWrites(other: object) {
			const options = {};
			options.transaction &&= transaction;
			unguarded(options);
			options.transaction = transaction;
			options.transaction ||= null;
			options.transaction ??= null;
			guarded(options);
			options.transaction &&= null;
			unguarded(options);
			Object.assign(options, {transaction, ...other});
			unguarded(options);
			Object.assign(options, {...other, transaction});
			guarded(options);
		}
		function replacement() {
			let options = {};
			options = {transaction};
			const alias = options;
			guarded(alias);
			options = alias;
			delete options.transaction;
			unguarded(alias);
		}
	`)
	checked := 0
	for _, call := range tsx.Preorder(file) {
		if !ast.IsCallExpression(call) || !ast.IsIdentifier(call.Expression()) {
			continue
		}
		name := call.Expression().Text()
		if name != "guarded" && name != "unguarded" {
			continue
		}
		checked++
		want := name == "guarded"
		if got := HasTransactionOption(tsx.Arguments(call)[0], typeChecker); got != want {
			t.Errorf("case %d %s returned %v, want %v", checked, tsx.Text(file, call), got, want)
		}
	}
	const expectedCalls = 24
	if checked != expectedCalls {
		t.Errorf("checked %d transaction calls, want %d", checked, expectedCalls)
	}
}

// Every call reads the same options object, in one block after another and in one flat list.
func TestOptionsSharedByTheCallsOfOneLongFunction(t *testing.T) {
	const calls = 6_000
	for _, unit := range []string{"use(options); note = 1;\n", "if (condition) { use(options); note = 1; }\n"} {
		file, typeChecker := optionProgram(t, `declare const transaction: object; declare const condition: boolean; declare let note: number;
			function use(value: unknown) { return value; }
			function run() { const options = {transaction};
			`+strings.Repeat(unit, calls)+`}`)
		active := 0
		jsretest.FinishesSoon(t, func() {
			for _, call := range tsx.Preorder(file) {
				if ast.IsCallExpression(call) && HasTransactionOption(tsx.Arguments(call)[0], typeChecker) {
					active++
				}
			}
		})
		if active != calls {
			t.Errorf("%q: %d calls on the transaction, want %d", unit, active, calls)
		}
	}
}
