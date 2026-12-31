package orm

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// A renamed operator pins the same rows, so it must not turn a bounded query into an unbounded one.
func TestRenamedFilterOperatorsStillPinRows(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"node_modules/typeorm/index.d.ts":             "export declare function Equal(value: any): any; export declare function In(value: any): any;",
		"node_modules/drizzle-orm/package.json":       `{"name":"drizzle-orm","version":"0.44.0"}`,
		"node_modules/drizzle-orm/index.d.ts":         "export declare function eq(a: any, b: any): any; export declare function and(...parts: any[]): any; export declare function inArray(a: any, b: any): any;",
		"node_modules/drizzle-orm/pg-core/index.d.ts": "export declare const pgTable: any, integer: any;",
		"case.ts": `import { Equal as is, In as oneOf } from 'typeorm';
import { eq as equals, and as all, inArray as within } from 'drizzle-orm';
import { pgTable, integer } from 'drizzle-orm/pg-core';
const users = pgTable("users", { id: integer().primaryKey() });
declare const ids: number[];
is(1); oneOf([1, 2]); oneOf(ids);
all(equals(users.id, 1)); within(users.id, ids);`,
	})
	file := project.File(t, "case.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	calls := map[string]*ast.Node{}
	for _, statement := range file.Statements.Nodes {
		if ast.IsExpressionStatement(statement) {
			call := statement.Expression()
			calls[testprogram.Text(file, call)] = call
		}
	}
	for _, text := range []string{"is(1)", "oneOf([1, 2])"} {
		if !isBoundedValue(calls[text], context) {
			t.Errorf("%s should pin a fixed number of rows", text)
		}
	}
	if isBoundedValue(calls["oneOf(ids)"], context) {
		t.Error("an In over a variable is not bounded")
	}
	if !drizzleConditionPins(context, calls["all(equals(users.id, 1))"]) {
		t.Error("expected the renamed and/eq to pin the row")
	}
	if drizzleConditionIdList(context, calls["within(users.id, ids)"]) == nil {
		t.Error("expected the renamed inArray to name its id list")
	}
}
