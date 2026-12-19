// Port of lib/performance/analyze.ts.
//
// Package perfcore is unit O-perf-core: the scan planner and program runner of lib/performance (compiler host,
// probe caches, config batches, shared libs, workspace sources and the per-program analyzer loop). The dispatch of
// analyze.ts itself (`analyzeFile`) is the foundation's analyzers/perf package; this unit only references it.
package perfcore

const unitID = "O-perf-core"
