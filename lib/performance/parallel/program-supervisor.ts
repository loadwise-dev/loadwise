// Hands a checker's programs to worker threads, largest first, and tells the main thread about any job a worker did not
// finish. The main thread blocks while it waits, so it cannot see a worker exit; this thread's event loop stays free.
import { Worker, workerData, type MessagePort } from 'node:worker_threads';
import { heartbeatSlot, notifyMainThread } from './program-messages.js';
import type { ProgramJob } from './program-job.js';
import type { SupervisorData, SupervisorReport, WorkerStatus } from './program-messages.js';

const data: SupervisorData = workerData;
const heartbeatMilliseconds = 1000;
const queue = [...data.jobs];
let running = 0;

function report(message: SupervisorReport): void {
  data.control.postMessage(message);
  notifyMainThread(data.signal);
}

function loseRemaining(reason: string): void {
  for (const job of queue.splice(0)) report({ kind: 'lost', index: job.index, reason });
}

function startWorker(port: MessagePort): void {
  const worker = new Worker(new URL('./program-worker.js', import.meta.url), {
    workerData: { ...data.settings, port, signal: data.signal },
    transferList: [port],
    resourceLimits: data.resourceLimits,
  });
  running += 1;
  let current: ProgramJob | undefined;
  let failure = 'its worker thread stopped';
  const dispatch = () => {
    current = queue.shift();
    if (current) worker.postMessage(current);
    else void worker.terminate();
  };
  worker.on('message', (status: WorkerStatus) => {
    if (status.kind === 'init-error') {
      failure = `its worker thread could not start (${status.message})`;
      void worker.terminate();
    } else dispatch();
  });
  worker.on('error', (error) => {
    failure = `its worker thread failed (${error.message})`;
  });
  worker.on('exit', () => {
    running -= 1;
    if (current) report({ kind: 'lost', index: current.index, reason: failure });
    current = undefined;
    // Without workers the main thread scans what is left.
    if (running === 0) {
      loseRemaining(failure);
      data.control.close();
    }
  });
}

// Unreferenced, so the supervisor still exits once its last worker has.
setInterval(() => Atomics.add(data.signal, heartbeatSlot, 1), heartbeatMilliseconds).unref();
Atomics.add(data.signal, heartbeatSlot, 1);
for (const port of data.ports) {
  try {
    startWorker(port);
  } catch {
    // The other workers take its share.
  }
}
if (running === 0) loseRemaining('no worker thread could start');
