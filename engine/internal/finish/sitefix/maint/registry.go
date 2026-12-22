package maint

import (
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/data"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
)

// maintTables is the generated "maint" section (scripts/go-engine/finish-data/maint.mjs).
type maintTables struct {
	FixRuleIDs []string `json:"fixRuleIds"`
}

var tables = sync.OnceValue(func() *maintTables {
	loaded := &maintTables{}
	data.Section("maint", loaded)
	return loaded
})

// registry holds the builder of every rule with a maintainability fix.
func (r *run) registry() sitefix.Registry {
	builders := sitefix.Registry{
		"stray-console":            r.strayConsole,
		"var-declaration":          r.varDeclaration,
		"unused-import":            r.unusedImport,
		"unused-local-function":    r.unusedLocalFunction,
		"unused-local-variable":    r.unusedLocalVariable,
		"focused-test-committed":   r.focusedTest,
		"dependency-cycle":         r.dependencyCycle,
		"deprecated-node-api":      r.deprecatedNodeAPI,
		"long-parameter-list":      r.longParameterList,
		"large-module":             r.largeModule,
		"duplicate-implementation": r.duplicateImplementation,
		"deep-control-flow":        r.deepControlFlow,
		"high-branch-complexity":   r.branchComplexity,
	}
	if r.options.StrictnessPreview && r.options.Project != nil {
		builders[strictnessRule] = r.strictTypeChecking
	}
	return builders
}
