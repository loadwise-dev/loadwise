// Port of lib/performance/parallel/program-messages.ts.
package parallel

// What the TypeScript passes between the main thread, the supervisor and the workers (ProgramWorkerSettings,
// ProgramWorkerData, ProgramReply, WorkerStatus, SupervisorData, SupervisorReport, the signal slots and
// notifyMainThread) is the thread plumbing of program-pool.ts. The Go engine has one process boundary instead: the
// request is protocol.Request (pillars, policy, reviewFixes, separatesAnalyzerSkips, snapshot, sqlParser, jobs), a
// worker's reply is protocol.Reply (kind outcome or error, with stderr lines, plans and the files read), and the
// stream of replies replaces the Atomics-based wake-up. A program a thread could not finish and the main thread
// scans itself ('lost', retryOnMainThread) has no counterpart: a goroutine's panic is answered as an error reply.
