import {
  MessageChannel,
  Worker,
  receiveMessageOnPort,
  type MessagePort,
  type WorkerOptions,
} from 'node:worker_threads';
import v8 from 'node:v8';
import type { ProgramJob } from './program-job.js';
import { heartbeatSlot, signalSlots } from './program-messages.js';
import type { ProgramReply, ProgramWorkerSettings, SupervisorData, SupervisorReport } from './program-messages.js';

const megabyte = 1024 * 1024;
// V8's own stack limit on the main thread; a worker keeps Node's reserve below the size it is given.
const mainStackKilobytes = 984;
const workerStackReserveKilobytes = 192;
// How long the waiting main thread sleeps before it looks at the ports again without a wake-up.
const pollMilliseconds = 1000;
// How long the supervisor may go without a heartbeat before the main thread scans the remaining jobs itself. It beats
// every second from an otherwise idle event loop, so only a supervisor that never started or has died stays silent.
const defaultSilenceLimitMilliseconds = 30_000;
// Options that apply only to the main entry script, each with a value. A worker that inherits them fails to start.
const mainScriptOptions = new Set(['--input-type', '-e', '--eval', '-p', '--print', '-pe']);
// Node names the options a worker refuses after this text, such as the per-process `--max-old-space-size`.
const refusedOptionsMessage = /invalid execArgv flags: (.+)$/;
const supervisorModule = new URL('./program-supervisor.js', import.meta.url);

const silentSupervisor = 'the worker supervisor stopped responding';

/** A job's result, or the reason no worker finished it, so the main thread scans it itself. */
type JobResult = ProgramReply | SupervisorReport;

// Workers get the heap and stack the main thread has, so a program fits, or overflows, alike on both.
function workerResourceLimits(): SupervisorData['resourceLimits'] {
  return {
    maxOldGenerationSizeMb: Math.floor(v8.getHeapStatistics().heap_size_limit / megabyte),
    stackSizeMb: (mainStackKilobytes + workerStackReserveKilobytes) / 1024,
  };
}

/**
 * The main thread's Node options without the ones that only apply to its own entry script, such as `--input-type`, or
 * undefined when it has none and workers can inherit them. Inherited options that a worker cannot use are ignored,
 * while the same options given explicitly make the worker refuse to start.
 */
function workerExecArgv(execArgv: readonly string[]): string[] | undefined {
  const kept: string[] = [];
  for (let index = 0; index < execArgv.length; index++) {
    const option = execArgv[index];
    const name = option.split('=', 1)[0];
    if (!mainScriptOptions.has(name)) kept.push(option);
    // Written as two arguments, the value follows the option.
    else if (name === option) index++;
  }
  return kept.length === execArgv.length ? undefined : kept;
}

function refusedOptions(error: unknown): Set<string> | undefined {
  if (!(error instanceof Error) || !('code' in error) || error.code !== 'ERR_WORKER_INVALID_EXEC_ARGV') return;
  const listed = refusedOptionsMessage.exec(error.message)?.[1];
  return listed ? new Set(listed.split(', ')) : undefined;
}

// Given explicitly, per-process options that an inheriting worker ignores make it refuse to start; it starts without them.
function startSupervisor(options: WorkerOptions): Worker {
  try {
    return new Worker(supervisorModule, options);
  } catch (error) {
    const refused = refusedOptions(error);
    if (!refused || !options.execArgv) throw error;
    return new Worker(supervisorModule, {
      ...options,
      execArgv: options.execArgv.filter((option) => !refused.has(option)),
    });
  }
}

function lostReports(jobs: readonly ProgramJob[], reason: string): SupervisorReport[] {
  return jobs.map((job) => ({ kind: 'lost', index: job.index, reason }));
}

function replyIndex(reply: ProgramReply): number {
  return reply.kind === 'outcome' ? reply.outcome.index : reply.index;
}

/**
 * Scans `jobs` on `workerCount` worker threads and blocks until each has a result, which keeps the scan synchronous for
 * its callers. Results come back by job index, whatever order the workers finished in.
 */
function runInWorkers(
  jobs: readonly ProgramJob[],
  workerCount: number,
  settings: ProgramWorkerSettings,
  silenceLimitMilliseconds = defaultSilenceLimitMilliseconds,
): Map<number, JobResult> {
  const signal = new Int32Array(new SharedArrayBuffer(Int32Array.BYTES_PER_ELEMENT * signalSlots));
  const channels = Array.from({ length: workerCount }, () => new MessageChannel());
  const control = new MessageChannel();
  const largestFirst = [...jobs].sort(
    (left, right) => right.sourceBytes - left.sourceBytes || left.index - right.index,
  );
  const supervisorData: SupervisorData = {
    jobs: largestFirst,
    ports: channels.map(({ port2 }) => port2),
    control: control.port2,
    signal,
    settings,
    resourceLimits: workerResourceLimits(),
  };
  let supervisor: Worker;
  try {
    supervisor = startSupervisor({
      workerData: supervisorData,
      transferList: [...supervisorData.ports, control.port2],
      execArgv: workerExecArgv(process.execArgv),
    });
  } catch (error) {
    for (const { port1, port2 } of [...channels, control]) {
      port1.close();
      port2.close();
    }
    const reason = `the worker supervisor could not start (${error instanceof Error ? error.message : error})`;
    return new Map(lostReports(jobs, reason).map((report) => [report.index, report]));
  }
  // The blocked main thread sees a supervisor failure as its silence; the error event arrives only after the scan and
  // would otherwise end the process.
  supervisor.on('error', () => {});
  const results = new Map<number, JobResult>();
  const lost: SupervisorReport[] = [];
  const answered = new Set<number>();
  const replyPorts: MessagePort[] = channels.map(({ port1 }) => port1);
  let lastHeartbeat = Atomics.load(signal, heartbeatSlot);
  let lastSignOfLife = Date.now();
  try {
    while (answered.size < jobs.length) {
      const seen = Atomics.load(signal, 0);
      let received = false;
      for (const port of replyPorts) {
        for (let message = receiveMessageOnPort(port); message; message = receiveMessageOnPort(port)) {
          const reply: ProgramReply = message.message;
          results.set(replyIndex(reply), reply);
          answered.add(replyIndex(reply));
          received = true;
        }
      }
      for (let message = receiveMessageOnPort(control.port1); message; message = receiveMessageOnPort(control.port1)) {
        const report: SupervisorReport = message.message;
        lost.push(report);
        answered.add(report.index);
        received = true;
      }
      const heartbeat = Atomics.load(signal, heartbeatSlot);
      if (received || heartbeat !== lastHeartbeat) {
        lastHeartbeat = heartbeat;
        lastSignOfLife = Date.now();
      } else if (Date.now() - lastSignOfLife >= silenceLimitMilliseconds) {
        // The supervisor never started or died, so nobody will answer the remaining jobs.
        lost.push(
          ...lostReports(
            jobs.filter((job) => !answered.has(job.index)),
            silentSupervisor,
          ),
        );
        break;
      }
      if (!received) Atomics.wait(signal, 0, seen, Math.min(pollMilliseconds, silenceLimitMilliseconds));
    }
  } finally {
    for (const port of [...replyPorts, control.port1]) port.close();
    void supervisor.terminate();
  }
  // A worker can send a result and still stop before it reports itself idle.
  for (const report of lost) if (!results.has(report.index)) results.set(report.index, report);
  return results;
}

export { runInWorkers, workerExecArgv };
export type { JobResult };
