package coreboundary

import (
	"encoding/json"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource2"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func errorValueStatement(source string) *ast.Node {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/app.ts", Path: "/app.ts"}, source, core.ScriptKindTS)
	return file.Statements.Nodes[0]
}

func TestErrorValuesBuiltInsAndCausePositions(t *testing.T) {
	for _, test := range []struct {
		source, name string
		cause        bool
	}{
		{"Error('bad')", "Error", false},
		{"new globalThis['TypeError']('bad', {['cause']: e})", "TypeError", true},
		{"new Error('bad', {...opts})", "Error", false},
		{"new Error('bad', {}, ...later)", "Error", false},
		{"AggregateError([], {cause: e})", "AggregateError", false},
		{"new AggregateError([], 'bad', {cause: e})", "AggregateError", true},
		{"new AggregateError(...args)", "AggregateError", true},
		{"new domain.Error()", "", false},
		{"new AppError()", "", false},
	} {
		expression := errorValueStatement("throw " + test.source).Expression()
		name := builtInErrorConstructed(expression, nil)
		cause := mayCarryCause(expression, name)
		if name != test.name || cause != test.cause {
			t.Errorf("%s: got %q, %t; want %q, %t", test.source, name, cause, test.name, test.cause)
		}
	}
}

func TestErrorValuesNonZeroAndThrowKinds(t *testing.T) {
	for _, test := range []struct {
		source, kind string
		nonZero      bool
	}{
		{"-0", "a number", false},
		{"+(1_000)", "a number", true},
		{"0x10", "a number", true},
		{"-0.5", "a number", true},
		{"1n", "a number", false},
		{"!1", "a number", false},
		{"(-(-1))", "a number", false},
		{"1 + 2", "", false},
		{"1 + ('value' + code)", "a string", false},
		{"undefined", "undefined", false},
		{"false", "a boolean", false},
		{"null", "null", false},
		{"[]", "an array", false},
	} {
		expression := errorValueStatement("throw " + test.source).Expression()
		kind, nonZero := nonErrorValueKind(expression, nil), isNonZeroLiteral(expression)
		if kind != test.kind || nonZero != test.nonZero {
			t.Errorf("%s: got %q, %t; want %q, %t", test.source, kind, nonZero, test.kind, test.nonZero)
		}
	}
}

func TestErrorValuesInterpolatedStack(t *testing.T) {
	for _, test := range []struct {
		args string
		want bool
	}{
		{"'%% %d %s', 1, err.stack", true},
		{"'%d %s', err.stack", false},
		{"'%s', {stack: err.stack}", false},
		{"'%o', {stack: err.stack, stack: 'lost'}", false},
		{"'%j', {stack: 'lost', stack: [err['stack']]}", true},
		{"'%O', [[[[[[err.stack]]]]]]", true},
		{"'%O', [[[[[[[err.stack]]]]]]]", false},
		{"`failed: ${err.stack}`", true},
		{"`failed: ${0}%s`, err.stack", true},
		{"'%s', other.stack", false},
		{"'%x %s', err.stack", true},
	} {
		clause := errorValueStatement("try {} catch (err) { logger.error(" + test.args + ") }").AsTryStatement().CatchClause
		call := tsx.Statements(clause.AsCatchClause().Block)[0].Expression()
		search := stackSearchContext{caught: caughtError(clause, nil), clause: clause}
		if got := hasInterpolatedStack(tsx.Arguments(call), search); got != test.want {
			t.Errorf("logger.error(%s): got %t, want %t", test.args, got, test.want)
		}
	}
}

func TestErrorValuesFallbackShadowing(t *testing.T) {
	for _, test := range []struct {
		source string
		want   bool
	}{
		{"catch { return 0 }", true},
		{"catch (err) { try {} catch (err) { log(err) } return 0 }", true},
		{"catch (err) { return other.err }", true},
		{"catch (err) { log(err); return 0 }", false},
		{"catch ({message}) { return 0 }", false},
		{"catch (err) { return 0; clean() }", false},
	} {
		trial := errorValueStatement("try { throw 1 } " + test.source).AsTryStatement()
		thrown := tsx.Statements(trial.TryBlock)[0]
		cache := map[*ast.Node]bool{}
		if got := returnsLocalFallback(thrown, nil, cache); got != test.want || len(cache) != 1 || cache[trial.CatchClause] != test.want {
			t.Errorf("%s: got %t, want %t, cache %v", test.source, got, test.want, cache)
		}
	}
}

func TestThrowStringPlanObjectKeys(t *testing.T) {
	plan := throwStringPlanObject(&coreresource2.ThrowStringPlanValue{
		Source:   coreresource2.ThrowStringSource{Text: "throw 'x'", FileName: "/app.ts"},
		Snapshot: model.FixSourceSnapshot{Hash: "abc", Membership: &model.FixSourceMembership{Root: "/", Hash: "def"}},
		Edit:     model.TextEdit{Start: 6, End: 9, Text: "new Error('x')"},
	})
	encoded, err := json.Marshal(plan)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"source":{"text":"throw 'x'","fileName":"/app.ts"},"snapshot":{"files":[],"hash":"abc","membership":{"root":"/","hash":"def"}},"edit":{"start":6,"end":9,"text":"new Error('x')"}}`
	if string(encoded) != want {
		t.Errorf("got %s, want %s", encoded, want)
	}
}
