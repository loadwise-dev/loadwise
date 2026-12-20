// Port of lib/performance/projects.ts.
package parallel

import (
	"path/filepath"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/architecturequalitydata"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/orm"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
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
	directory := rule.ScanOf(fileSystem).CurrentDirectory
	for _, finding := range findings {
		finding.Set("file", system.RelativeToCurrentDirectory(directory, finding.File()))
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
// missing file.
func sourceBytes(fileSystem vfs.FS, filename string, preRead map[string]*string) int {
	resolved := tspath.ResolvePath(system.CurrentDirectory(fileSystem), filename)
	key := perfcore.CanonicalFileName(filepath.FromSlash(resolved))
	if text := preRead[key]; text != nil {
		return jskit.Length(*text)
	}
	info := fileSystem.Stat(resolved)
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
