// Port of lib/maintainability/types/policy.ts.
package model

import "github.com/microsoft/typescript-go/loadwise/internal/jskit"

// SizeLimits are the thresholds for the size rules; the "maintainability" config section can override each one under
// "limits".
type SizeLimits struct {
	LargeModuleLines   int
	LargeClassMembers  int
	LongParameterCount int
}

// AnalysisLimits are the per-file limits after applying rule options and matching overrides.
type AnalysisLimits struct {
	SizeLimits
	MaxDepth              *int
	MaxComplexity         *int
	MaxClassLines         *int
	AllowedConsoleMethods []string
	MinDuplicateNodes     *int
}

// PlacementRule is a placement rule as written in the policy file, before it is validated. Both members are
// unvalidated JSON values (nil when absent).
type PlacementRule struct {
	Suffix any
	Under  any
}

// TypescriptExecution is how TypeScript files run: "emit" or "node".
type TypescriptExecution string

const (
	TypescriptExecutionEmit TypescriptExecution = "emit"
	TypescriptExecutionNode TypescriptExecution = "node"
)

// DataAccessPolicy is the validated `dataAccess` section: packages and project paths only approved folders may import.
type DataAccessPolicy struct {
	Modules             *jskit.Set[string]
	LocalPaths          []string
	AllowedPaths        []string
	TypescriptExecution TypescriptExecution
}

// MaintainabilityPolicy is the project policy the scan modes read.
type MaintainabilityPolicy struct {
	Exclude          []string
	Boundaries       []FolderBoundary
	Placement        []PlacementRule
	DataAccess       *DataAccessPolicy
	DeclarativeRules []DeclarativeImportRule
	Limits           SizeLimits
	// LimitsFor is nil when undefined.
	LimitsFor func(file string) AnalysisLimits
	// IsIgnored is set by the CLI when the workspace config ignores files; nil otherwise.
	IsIgnored func(file string, subtree bool) bool
}
