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

// registry holds the ported builders whose output is byte-identical to the JavaScript, plus the extraction builders
// when Options.Undecided can take the findings they leave to JavaScript; any other rule keeps its JavaScript builder.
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
	}
	if r.options.StrictnessPreview && r.options.Project != nil {
		builders[strictnessRule] = r.strictTypeChecking
	}
	if r.options.Undecided != nil {
		for ruleID, builder := range r.extractionRegistry() {
			builders[ruleID] = builder
		}
	}
	return builders
}

// extractionRegistry holds the builders that may move a statement into a new TypeScript function with typed
// parameters. TypeScript prints the members of a union in type-id order, which follows the order the checker happened
// to create them; typescript-go sorts them its own way, so a parameter typed `2 | 1 | 3` or `Row | Cell` prints
// differently. Everything else they produce is byte-identical.
func (r *run) extractionRegistry() sitefix.Registry {
	return sitefix.Registry{
		"deep-control-flow":      r.deepControlFlow,
		"high-branch-complexity": r.branchComplexity,
	}
}
