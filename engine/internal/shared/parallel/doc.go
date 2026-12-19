// Package parallel is unit O-perf-parallel: lib/performance/parallel and lib/performance/projects.ts.
//
// The Go engine replaces what the TypeScript does with worker threads. The Node planner (projects.ts scanSources)
// stays authoritative and sends its planned programs to the engine as protocol.Job values; the engine's own pool
// (engine.Run) scans them on goroutines, largest first, and answers with protocol.Reply values that Node merges in
// serial order. So the thread plumbing (program-pool.ts, program-supervisor, program-messages.ts reply plumbing,
// the structured-clone parts of finding-plans.ts and worker-policy.ts) has no Go counterpart, and the planner, the
// merge and the settle step touch Node-only state (console.error, the scan cache, flow-skip notes).
//
// What is ported here is what is pure: the concurrency settings and worker count, the plan detach/attach over
// rule.Finding.Plans, the job and outcome shapes (aliases of the protocol), the pool's option filter, the
// performance-rule filter and the helpers of projects.ts that need only Go-side dependencies.
package parallel

const unitID = "O-perf-parallel"
