import type { MessagePort } from 'node:worker_threads';
import type { PillarName } from '../../shared/types/pillar-name.js';
import type { SchemaSnapshot } from '../types/db-snapshot.js';
import type { ProgramJob, ProgramOutcome } from './program-job.js';
import type { PortablePolicy } from './worker-policy.js';
import type { PortablePlans } from './finding-plans.js';

/** What every program worker starts with, besides the port its replies go to. */
interface ProgramWorkerSettings {
  pillars: PillarName[];
  policy?: PortablePolicy;
  reviewFixes: boolean;
  /** Whether analyzer failures go to their own lists rather than beside unparsed files. */
  separatesAnalyzerSkips: boolean;
  snapshot?: SchemaSnapshot;
  sqlParser: boolean;
  /** Whether the main thread's scan cache needs the files this thread reads. */
  watchesReads: boolean;
}

interface ProgramWorkerData extends ProgramWorkerSettings {
  /** Where the replies go: straight to the main thread, which reads them while it waits. */
  port: MessagePort;
  /** Bumped and notified after every reply, which the waiting main thread sleeps on. */
  signal: Int32Array;
}

/**
 * A program's result for the main thread: its outcome and the findings' fix plans, or its error, plus what it printed
 * and the paths it read. An error the main thread would not have hit, such as a finding a worker cannot return, asks
 * the main thread to scan the program itself.
 */
type ProgramReply =
  | {
      kind: 'outcome';
      outcome: ProgramOutcome;
      plans: Array<[number, PortablePlans]>;
      stderr: string[];
      reads: string[];
      listings: string[];
    }
  | { kind: 'error'; index: number; message: string; stderr: string[]; retryOnMainThread: boolean };

/** What a program worker tells the supervisor: it can take a job. */
type WorkerStatus = { kind: 'ready' } | { kind: 'idle' } | { kind: 'init-error'; message: string };

/** What the supervisor starts with. */
interface SupervisorData {
  /** Largest first. */
  jobs: ProgramJob[];
  ports: MessagePort[];
  control: MessagePort;
  signal: Int32Array;
  settings: ProgramWorkerSettings;
  resourceLimits: { maxOldGenerationSizeMb: number; stackSizeMb: number };
}

/** The supervisor's word to the main thread: a job no worker finished, which the main thread then scans itself. */
type SupervisorReport = { kind: 'lost'; index: number; reason: string };

// The signal's first slot counts replies and wakes the main thread; the second is the supervisor's heartbeat, which
// tells the waiting main thread the supervisor is still alive.
const signalSlots = 2;
const heartbeatSlot = 1;

/** Wakes the main thread after a message to it. */
function notifyMainThread(signal: Int32Array): void {
  Atomics.add(signal, 0, 1);
  Atomics.notify(signal, 0);
}

export { heartbeatSlot, notifyMainThread, signalSlots };
export type { ProgramReply, ProgramWorkerData, ProgramWorkerSettings, SupervisorData, SupervisorReport, WorkerStatus };
