// Package plan builds the engine requests `loadwise check` sends before any analysis runs, from its command line and
// working directory alone: the source child's first markup scan, the source child's first program request and the
// maint child's scan.
//
// It mirrors prepareSourceScan, scanSources and parallelScan of lib/performance/projects.ts, planConfigBatches of
// lib/performance/program-batches.ts, engineRequest and runScanKind of lib/performance/engine/go-engine.ts,
// planGoPrograms of lib/performance/engine/go-programs.ts, goWorkerCount and machineResources of
// lib/performance/parallel/concurrency.ts, the child budget of lib/shared/reporting/pillars.ts, scanMarkupInGo of
// lib/accessibility/engine-markup.ts, and scanSources and scanInGo of lib/maintainability/scan.ts and
// lib/maintainability/engine-scan.ts. Command-line parsing, settings, child selection, file listing and config
// parsing come from the sibling packages lwconfig, workspace, files and tsconfig.
//
// Only the first program request is planned: every later one depends on what the engine reported for the earlier
// ones (the files it scanned), which a plan cannot know.
package plan
