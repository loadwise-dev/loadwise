// Port of lib/performance/types/program-scan.ts.
package model

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
)

// AnalyzerSkips are the skipped files by pillar name or "standaloneReliability"; a key is absent when nothing was
// recorded. The slices are appended to while the scan runs.
type AnalyzerSkips = *jskit.Map[string, *[]SkippedFile]

// ProgramScanOptions is what `analyzeProgram` scans and how; everything but the program has a default.
type ProgramScanOptions struct {
	Program *compiler.Program
	// Inputs are the root files to report on; nil defaults to all of the program's roots.
	Inputs []string
	// Scanned holds canonical names of files already scanned, shared across programs.
	Scanned            *jskit.Set[string]
	Policy             PerformancePolicy
	UnresolvedPackages *jskit.Set[string]
	Analyzers          []SourceAnalyzer
	// SkippedFiles is where unparsable files are recorded; without it they throw.
	SkippedFiles *[]SkippedFile
	// AnalyzerFailures is where analyzer failures are recorded when `SkippedFiles` is absent, so a watch keeps the other
	// files.
	AnalyzerFailures *[]SkippedFile
	// AnalyzerSkips separates analyzer failures from parser failures when a scan serves multiple checkers.
	AnalyzerSkips AnalyzerSkips
}
