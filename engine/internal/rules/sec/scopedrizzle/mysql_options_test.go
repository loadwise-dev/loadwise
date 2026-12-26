package scopedrizzle

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/securitybindings"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Cases of the TypeScript db option shape tests; "" stands for TypeScript's undefined.
func inspected(t *testing.T, source string) (*testprogram.Project, *ast.SourceFile, *ast.Node) {
	t.Helper()
	project := testprogram.New(t, map[string]string{"main.ts": source})
	sourceFile := project.File(t, "main.ts")
	return project, sourceFile, testprogram.SinkArgument(t, sourceFile, "inspect")
}

func TestSqlAndValuesOfQueryOptions(t *testing.T) {
	for _, test := range []struct{ statements, sql, values string }{
		{"const patch = { sql: 'second', values: [2] }; inspect({ sql: 'first', values: [1], ...patch });", "second", "[2]"},
		{"declare const patch: object; inspect({ sql: 'first', values: [1], ...patch });", "", ""},
		{"const patch = { sql: 'second' }; patch.sql = 'third'; inspect({ sql: 'first', ...patch });", "", ""},
		{"const config = { sql: 'first', values: [1] }; config.other = 'label'; inspect(config);", "first", "[1]"},
		{"const config = { sql: 'first', values: [1] }; config.values = [2]; inspect(config);", "", ""},
		{"const config = { sql: 'first', values: [1] }; config.values.push(2); inspect(config);", "first", ""},
		{"const values = [1]; values[0] = 2; inspect('first', values);", "first", ""},
		{"const values = [1]; inspect('first', values); values.push(2);", "first", "values"},
	} {
		project, sourceFile, argument := inspected(t, "declare function inspect(options: unknown, values?: unknown): void; "+test.statements)
		base := &rule.Context{Checker: project.Checker, File: sourceFile}
		context := &model.SecurityRuleContext{Context: base, LibraryCall: func(call *ast.Node) *model.LibraryCall {
			return securitybindings.LibraryCall(call, base)
		}}
		got := SqlAndValues(argument.Parent, context)
		sql, values := "", ""
		if got.Sql != nil {
			sql = *got.Sql
		}
		if got.Values != nil {
			values = testprogram.Text(sourceFile, got.Values)
		}
		if sql != test.sql || values != test.values {
			t.Errorf("%s: sql %q values %q", test.statements, sql, values)
		}
	}
}

func TestListBindingsStopAtAnUnknownSpread(t *testing.T) {
	for _, test := range []struct {
		list string
		want []string
	}{
		{"[...['red'], ...['green'], 'blue']", []string{"'red'", "'green'", "'blue'"}},
		{"[...[], 'blue']", []string{"'blue'", "", ""}},
		{"['red', ...rest, 'blue']", []string{"'red'", "", ""}},
	} {
		_, sourceFile, list := inspected(t, "declare const rest: string[]; declare function inspect(values: unknown): void; inspect("+test.list+");")
		got := []string{}
		for _, value := range ListBindings(list, 3) {
			text := ""
			if value != nil {
				text = testprogram.Text(sourceFile, value)
			}
			got = append(got, text)
		}
		if !slices.Equal(got, test.want) {
			t.Errorf("%s: %q", test.list, got)
		}
	}
}
