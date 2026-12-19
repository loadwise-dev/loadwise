// Port of lib/performance/parallel/program-job.ts.
package parallel

import (
	"github.com/microsoft/typescript-go/loadwise/internal/protocol"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// programJob is one program of a checker's scan, planned on the main thread in serial order and built wherever it
// runs. The engine's request carries it as protocol.Job (the same fields, plus the config the settings were read
// from, which the Go engine parses itself).
type programJob = protocol.Job

// programOutcome is everything a program's scan changes outside its findings, so the main thread can apply it in
// serial order: protocol.Outcome, which Node finishes (relative file names, pillar stamps, canonical scanned names).
type programOutcome = protocol.Outcome

// jobEnvironment is what stays the same for every program a thread scans. The engine builds it from the request
// (pillars, policy, reviewFixes, separatesAnalyzerSkips).
type jobEnvironment struct {
	Analyzers []model.SourceAnalyzer
	// Policy is nil when undefined.
	Policy                 model.PerformancePolicy
	ReviewFixes            bool
	SeparatesAnalyzerSkips bool
}

// The rest of program-job.ts has no Go counterpart: createThreadCaches, jobProbes and scanJob are the engine's
// load.go, host.go and run.go (shared parses, the cached file system, virtualScripts as host overrides, one
// goroutine and checker per program), and runProgramJob's scoped state (withReviewFixes, withTaintLimits,
// withSourceScanInventories, withCallNameInventory) is the per-scan and per-program state of rule.Scan and
// rule.Program, which holds no package-level variables.
