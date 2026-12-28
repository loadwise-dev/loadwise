package plan

import (
	"encoding/json"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
	"github.com/loadwise-dev/loadwise/engine/internal/plan/workspace"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// SourceScan is what the source child (perf -p ... --with ...) holds once scanSources and its markup scans are done,
// before checkWithPillars of cli-scan.ts splits it into reports. Child.Notes hold its stderr up to that point.
type SourceScan struct {
	// Defects are what failed inside Loadwise in a part of the scan that is listed as skipped.
	Defects []string
	// Failure is what ends the child before it prints a report; nil when it runs to its end.
	Failure *ChildFailure
	// Source is the discovery the scan ran for.
	Source *workspace.Source
	// Settings are those of the folder the child scans, which its reports are finished with.
	Settings *lwconfig.Settings
	// Pillars are the analyzers of the scan (sharedAnalyzers), in order.
	Pillars []string
	// Listing answers with the working tree's listing the planner already made, or nil without a clean one.
	Listing model.GitEntrySource
	// Skipped is true when the child scanned no program (markup only); the fields of the ScanResult are then unset.
	Skipped bool

	// ScannedFiles, StandaloneCoverage, Findings, SkippedFiles and BatchedConfigs are the ScanResult of
	// analyzeCliSources. Findings carry their pillar when the scan has several analyzers.
	ScannedFiles       int
	StandaloneCoverage *model.StandaloneCoverage
	Findings           []*rule.Finding
	SkippedFiles       []model.SkippedFile
	BatchedConfigs     []BatchedConfig
	// AnalyzerSkips are the analyzerSkips checkWithPillars collects, by list name.
	AnalyzerSkips map[string][]model.SkippedFile
	// Taint is what the programs' taint analysis left out (addTaintLimitTotals).
	Taint TaintTotals

	// PerformanceMarkup is the perf markup scan of cli-scan.ts; nil when the child runs none.
	PerformanceMarkup *MarkupResult
	// AccessibilityMarkup is the a11y markup scan reportPillar runs; nil when the child has no a11y report.
	AccessibilityMarkup *MarkupResult

	// SecurityFiles takes the project-file scan started beside the programs; nil without a security report.
	SecurityFiles SecurityFiles
	// SchemaFindings takes the schema file checks Options.StartSchemaScan started; nil without that option.
	SchemaFindings SchemaFindings
	// ExitNotes are the lines the child writes to stderr as it exits, after those of its reports.
	ExitNotes []string
	// NoteKeys are the noteOnce keys the child has printed, for the notes its reports print after the scan.
	NoteKeys map[string]bool
}

// ChildFailure is a source child that failed.
type ChildFailure struct {
	Message string
	// Internal marks a failure of Loadwise itself, which no project content should reach.
	Internal bool
}

// TaintTotals are the counts of takeTaintLimitNote of lib/security/taint/limits.ts.
type TaintTotals = taintTotals

// BatchedConfig is a config split into several programs (BatchedConfig of the performance scan result).
type BatchedConfig struct {
	Config  string `json:"config"`
	Batches int    `json:"batches"`
}

// MarkupResult is what scanMarkupInGo of engine-markup.ts returns, and the notes it prints.
type MarkupResult struct {
	// Result is the engine's ScanResult JSON, before restoreUndefinedKeys and the related paths' normalisation.
	Result json.RawMessage
	Notes  []string
}
