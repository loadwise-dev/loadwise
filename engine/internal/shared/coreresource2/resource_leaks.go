// Port of lib/reliability/resource-leaks.ts.
package coreresource2

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/rel"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	ruleresource "github.com/loadwise-dev/loadwise/engine/internal/rules/rel/coreresource"
	sharedresource "github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// unitID is the porting unit that owns resource-leaks.ts.
const unitID = "H-rel-core-resource-2"

func init() {
	rule.Register(rule.Entry{
		Hook: rel.HookFile,
		Name: "resource-leaks#checkResourceLeaks",
		Unit: unitID,
		// The rules belong to R-rel-core-resource; this function only dispatches its three checks.
		Rules: []string{
			"browser-not-closed", "db-pool-client-not-released", "file-handle-not-closed", "interval-not-cleared",
			"query-runner-not-released",
		},
		File: func(context *rule.Context) { CheckResourceLeaksIn(context, rel.RelativeFile(context)) },
	})
}

// resourceLeaksPillar is the analyzer name of the context CheckResourceLeaks builds for its three checks.
const resourceLeaksPillar = "reliability"

// fileSystem is added because IsIgnoredSource reads project files.
// The three checks of the Go engine emit through a *rule.Context, which this signature cannot carry, so a context for
// the file is built here; a caller that holds the file's context calls CheckResourceLeaksIn instead.
// The registered entry calls CheckResourceLeaksIn, so this signature has no caller in the engine.
func CheckResourceLeaks(fileSystem vfs.FS, sourceFile *ast.SourceFile, file string, checker *checker.Checker) []*rule.Finding {
	if sharedresource.IsIgnoredSource(fileSystem, sourceFile, file) {
		return []*rule.Finding{}
	}
	context := rule.NewContext(&rule.Scan{FS: fileSystem}, nil, sourceFile, resourceLeaksPillar)
	context.Checker = checker
	runResourceLeakChecks(context)
	return append([]*rule.Finding{}, context.Findings()...)
}

// CheckResourceLeaksIn is checkResourceLeaks for a caller that holds the file's context: the findings are emitted to it.
// file is the project-relative file name of the finding, `RelativeFile(context)` of the reliability analyzer.
func CheckResourceLeaksIn(context *rule.Context, file string) {
	if sharedresource.IsIgnoredSource(context.FS(), context.File, file) {
		return
	}
	runResourceLeakChecks(context)
}

// runResourceLeakChecks is the body after the ignore check: checkAcquisitions, checkIntervals and
// checkCallbackCheckouts in that order.
func runResourceLeakChecks(context *rule.Context) {
	ruleresource.CheckAcquisitions(context)
	ruleresource.CheckIntervals(context)
	ruleresource.CheckCallbackCheckouts(context)
}
