// A worker thread that scans whole programs for a checker. Jobs come from the supervisor; results go straight to the
// main thread.
import fs from 'node:fs';
import { syncBuiltinESMExports } from 'node:module';
import { parentPort, workerData } from 'node:worker_threads';
import { notifyMainThread } from './program-messages.js';
import { detachPlans, UnportableFinding } from './finding-plans.js';
import type { ProgramJob } from './program-job.js';
import type { ProgramReply, ProgramWorkerData, WorkerStatus } from './program-messages.js';

const data: ProgramWorkerData = workerData;
const reads = new Set<string>();
const listings = new Set<string>();
const stderr: string[] = [];

function pathArgument(argument: unknown): string | undefined {
  if (typeof argument === 'string') return argument;
  if (argument instanceof URL) return argument.protocol === 'file:' ? decodeURIComponent(argument.pathname) : undefined;
  if (Buffer.isBuffer(argument)) return argument.toString();
  return undefined;
}

// The main thread's scan cache wraps its own `fs`; a worker has a separate one, so its reads are listed for the main
// thread to note.
function watchReads(): void {
  const watched = (read: (...call: never[]) => unknown, into: Set<string>) =>
    function watchedRead(this: unknown, ...call: unknown[]): unknown {
      const file = pathArgument(call[0]);
      if (file !== undefined) into.add(file);
      return Reflect.apply(read, this, call);
    };
  for (const name of ['readFileSync', 'openSync', 'statSync', 'lstatSync', 'existsSync', 'accessSync'] as const) {
    Object.assign(fs, { [name]: watched(fs[name], reads) });
  }
  for (const name of ['readdirSync', 'opendirSync'] as const)
    Object.assign(fs, { [name]: watched(fs[name], listings) });
  syncBuiltinESMExports();
}

function captureOutput(): void {
  // Notes print on the main thread in serial order, after the program they belong to.
  console.error = (...parts: unknown[]) => stderr.push(parts.map(String).join(' '));
  console.warn = console.error;
}

function takeOutput(): string[] {
  return stderr.splice(0);
}

function reply(message: ProgramReply): void {
  data.port.postMessage(message);
  notifyMainThread(data.signal);
}

function tellSupervisor(status: WorkerStatus): void {
  parentPort?.postMessage(status);
}

async function start(): Promise<void> {
  if (data.watchesReads) watchReads();
  captureOutput();
  const [{ createThreadCaches, runProgramJob }, { analyzersFor }, { rebuildPolicy }, { useSnapshot }] =
    await Promise.all([
      import('./program-job.js'),
      import('./worker-analyzers.js'),
      import('./worker-policy.js'),
      import('../schema/context.js'),
    ]);
  if (data.sqlParser) await (await import('../sql/pg-parser.js')).ensureLoaded();
  useSnapshot(data.snapshot);
  const environment = {
    analyzers: await analyzersFor(data.pillars),
    policy: data.policy && rebuildPolicy(data.policy),
    reviewFixes: data.reviewFixes,
    separatesAnalyzerSkips: data.separatesAnalyzerSkips,
  };
  const caches = createThreadCaches();
  // Loading the settings can print notes the main thread already printed.
  takeOutput();
  parentPort?.on('message', (job: ProgramJob) => {
    reads.clear();
    listings.clear();
    try {
      const outcome = runProgramJob(job, environment, caches);
      const plans = detachPlans(outcome.findings);
      reply({ kind: 'outcome', outcome, plans, stderr: takeOutput(), reads: [...reads], listings: [...listings] });
    } catch (error) {
      const message = error instanceof Error ? error.message : String(error);
      // The serial scan never copies findings, so a copy that fails is this thread's problem, not the program's.
      const retryOnMainThread =
        error instanceof UnportableFinding || (error instanceof Error && error.name === 'DataCloneError');
      reply({ kind: 'error', index: job.index, message, stderr: takeOutput(), retryOnMainThread });
    }
    tellSupervisor({ kind: 'idle' });
  });
  tellSupervisor({ kind: 'ready' });
}

start().catch((error: unknown) => {
  tellSupervisor({ kind: 'init-error', message: error instanceof Error ? error.message : String(error) });
});
