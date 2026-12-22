package coreresource2

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
)

func TestGroupByFinishesItsCallbackButDoesNotAwaitIt(t *testing.T) {
	project := testprogram.New(t, map[string]string{"case.ts": `const items = [1, 2];
let total = 0;
Object.groupBy(items, (item) => total += item);
Map.groupBy(items, (item) => total += item);
Object.groupBy(items, async (item) => total += await Promise.resolve(item));
const deferred = { groupBy(items, callback) { setTimeout(callback, 0); } };
deferred.groupBy(items, (item) => total += item);
Map.groupBy(() => total++, (item) => item);
`}, func(options *core.CompilerOptions) { options.Lib = []string{"lib.es2024.d.ts"} })
	finished := []bool{}
	for _, statement := range project.File(t, "case.ts").Statements.Nodes {
		if !ast.IsExpressionStatement(statement) || !ast.IsCallExpression(statement.AsExpressionStatement().Expression) {
			continue
		}
		for _, argument := range statement.AsExpressionStatement().Expression.Arguments() {
			if ast.IsArrowFunction(argument) {
				finished = append(finished, FinishesBeforeCallerContinues(argument, project.Checker))
			}
		}
	}
	if want := []bool{true, true, false, false, false, true}; !slices.Equal(finished, want) {
		t.Errorf("finished = %v, want %v", finished, want)
	}
}
