// Port of lib/maintainability/scan-worker.ts.

package orm

// TODO(F-scan-program): scan-worker.ts is a worker_threads entry that stays in Node (its batch protocol types
// BatchRequest, BatchReply and ScanWorkerData live in shared/model); there is no exported API to port here.
