// Port of lib/performance/projects.ts.
package parallel

import (
	"path/filepath"

	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/maint/architecturequalitydata"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/orm"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfcore"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
)

// sourceScanOptions is what a caller passes: one config or several, or explicit files; `onlyFiles` keeps just the
// changed ones.
type sourceScanOptions struct {
	// Project holds `project` when it is one config or an array of them; nil when undefined.
	Project   []string
	Ownership *coresyntaxast.WorkspaceSourceOwnership
	Files     []string
	// StandaloneFiles are sources of workspace packages without a config, checked with the standalone defaults beside
	// the configs.
	StandaloneFiles    []string
	StandaloneScope    []string
	StandaloneExcluded []string
	// AnalyzerSkips keeps analyzer-specific skips out of other checkers' reports.
	AnalyzerSkips model.AnalyzerSkips
	Policy        model.PerformancePolicy
	OnlyFiles     func(filename string) bool
	Analyzers     []model.SourceAnalyzer
	// PreRead maps a canonical name to its text; a nil pointer is `undefined`.
	PreRead            map[string]*string
	AllowNoSourceFiles bool
}

// includesReliabilityAnalyzer is `analyzers?.includes(reliabilityAnalyzer)`. The TypeScript compares the analyzer
// objects; Go values holding functions do not compare, and no other analyzer has the reliability pillar.
func includesReliabilityAnalyzer(analyzers []model.SourceAnalyzer) bool {
	for _, analyzer := range analyzers {
		if analyzer.Pillar == model.PillarNameReliability {
			return true
		}
	}
	return false
}

// standaloneReliabilityFindings: reliability rules that need no types also run on source files outside every
// analyzed program.
func standaloneReliabilityFindings(
	fileSystem vfs.FS,
	analyzers []model.SourceAnalyzer,
	options orm.StandaloneOptions,
) []*rule.Finding {
	if !includesReliabilityAnalyzer(analyzers) {
		return []*rule.Finding{}
	}
	findings := orm.StandaloneFindings(fileSystem, options)
	for _, finding := range findings {
		finding.Set("file", system.RelativeToWorkingDirectory(finding.File()))
		if len(analyzers) > 1 {
			finding.Set("pillar", string(architecturequalitydata.SourcePillarOf(finding.RuleID(), model.PillarNameReliability)))
		}
	}
	return findings
}

// parallelScan is what scanning programs on worker threads needs; a scan without it keeps every program on the main
// thread. The engine request (protocol.Request) is its Go counterpart.
type parallelScan struct {
	Concurrency concurrencySetting
	Environment jobEnvironment
}

// sourceBytes is the size of a root: the pre-read text's length in UTF-16 units, or the file's size on disk; 0 for a
// missing file. path.resolve is filepath.Abs, which also starts from the process's working directory.
func sourceBytes(fileSystem vfs.FS, filename string, preRead map[string]*string) int {
	resolved, err := filepath.Abs(filename)
	if err != nil {
		resolved = filepath.Clean(filename)
	}
	key := perfcore.CanonicalFileName(resolved)
	if text := preRead[key]; text != nil {
		return jskit.Length(*text)
	}
	info := fileSystem.Stat(filename)
	if info == nil {
		return 0
	}
	return int(info.Size())
}

// analyzeSources, scanSources (and its closures), knownPillar and parallelScan's planning stay in Node: the planner
// is authoritative (docs: go-engine-architecture.md section 2). It reads the configs with the compiler's own
// path and glob functions, owns the scan's cross-program state (merged findings, scanned set, notes, schema tooling,
// email routes, component scripts) and sends the planned programs to the engine as protocol.Job values, one round
// per runPending(). The Go engine's counterparts of what the planner calls: perfcore.ParseProjectConfig and
// engine/load.go (configs), perfcore.PlanConfigBatches (batches), engine/standalone.go (the standalone sweep),
// coresyntaxast.ScanEntries (entries).
