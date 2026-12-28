// Package perfcore is unit O-perf-core: the performance scan planner and program runner (compiler host, probe caches,
// config batches, shared libs, workspace sources and the per-program analyzer loop). The dispatch of `analyzeFile` is
// the foundation's analyzers/perf package; this unit only references it.
package perfcore

const unitID = "O-perf-core"
