// Port of lib/maintainability/types/scan-report.ts.
package model

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// ScanOptions is how a scan is limited and tuned.
type ScanOptions struct {
	// ParallelFrom is the file count from which analysis moves to worker threads; nil when undefined.
	ParallelFrom *int
	// InScope limits the report to files the caller cares about; nil when undefined.
	InScope func(file string) bool
	// IndexIdentifiers keeps each file's identifier index for private-method fixes.
	IndexIdentifiers bool
	// MayEnableRule says whether the effective config can enable a rule anywhere; a changed-lines scan reports only
	// those it skipped.
	MayEnableRule func(ruleID string) bool
}

// SourceCoverage is how much of the project a source scan covered.
type SourceCoverage struct {
	DiscoveredFiles       int
	ScannedFiles          int
	DependencyFiles       int
	PlacementFiles        int
	ResolvedInternalEdges int
	LanguageCounts        *jskit.Map[string, int]
}

// SourceCoverageInput is what a source scan looked at, from which its coverage is counted.
type SourceCoverageInput struct {
	Inventory          []string
	JsFiles            []string
	OtherSources       []string
	Edges              []ModuleEdge
	PlacementRuleCount int
	InScope            func(file string) bool
}

// SourceScan is the result of scanning a project's source files; its mode is always "source".
type SourceScan struct {
	SourceCoverage
	Findings     []*rule.Finding
	SkippedFiles []SkippedFile
	// SkippedRules are the rules a changed-lines scan did not run, because they need every file. Absent from full
	// scans.
	SkippedRules []string
	// PartialRules are the rules a changed-lines scan ran only on the changed files' part of the project, such as
	// cycles through them.
	PartialRules      []string
	IgnoredAllSources bool
	IdentifierIndex   *jskit.Map[string, string]
	// Defects are the details of the faults of Loadwise that left files out.
	Defects []string
}
