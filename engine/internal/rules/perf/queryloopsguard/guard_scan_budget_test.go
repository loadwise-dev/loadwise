package queryloopsguard

import (
	"slices"
	"strconv"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

// test/performance/guard-query-scan-budget.test.ts.
func TestGuardRegistrationDiscoveryStopsAtTheFileBudgetWithinADirectory(t *testing.T) {
	files := map[string]string{
		"/project/nested/at-limit.ts":    "app.useGlobalGuards(AtLimitGuard);",
		"/project/nested/over-budget.ts": "app.useGlobalGuards(OverBudgetGuard);",
		"/project/node_modules/x.ts":     "app.useGlobalGuards(DependencyGuard);",
		"/project/types.d.ts":            "",
		"/project/readme.md":             "",
	}
	// With at-limit.ts these fill the budget.
	for index := range maxScannedFiles - 1 {
		files["/project/file-"+strconv.Itoa(index)+".js"] = ""
	}
	fileSystem := vfstest.FromMap(files, true)
	program := &rule.Program{FS: fileSystem, Scan: &rule.Scan{CurrentDirectory: "/project", FS: fileSystem}}
	found := scanProject("/project", &rule.Context{Scan: program.Scan, Program: program})
	names := []string{}
	for _, scope := range registrationScopes {
		names = append(names, found[scope].Values()...)
	}
	if !slices.Equal(names, []string{"AtLimitGuard"}) {
		t.Errorf("registered %v", names)
	}
}
