package injectionmysql

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

// The check used to recurse until the process died, taking every checker's report with it.
func TestFilterBranchesNamingEachOtherAreCheckedOnce(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"main.ts": `const head = { $and: [tail] };
const tail = { $and: [head] };
declare function inspect(value: unknown): void;
inspect({ $or: [head, head] });`,
	})
	sourceFile := project.File(t, "main.ts")
	context := &model.SecurityRuleContext{Context: &rule.Context{Checker: project.Checker, File: sourceFile}}
	checkFilter(testprogram.SinkArgument(t, sourceFile, "inspect"), context, nil)
	if len(context.OpenFilterBranches) != 0 {
		t.Errorf("branches left open: %d", len(context.OpenFilterBranches))
	}
}
