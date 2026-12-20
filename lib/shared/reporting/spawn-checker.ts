import { spawn, type ChildProcess } from 'node:child_process';
import { constants } from 'node:os';
import { ChildOutput, defaultMaxOutputBytes } from './child-output.js';
import { checkerGroupVariable, killWindowsTree } from '../check-watch-process.js';
import { cliEntryPath } from '../package-root.js';
import { allowedHeapMegabytes, childHeapFlags, isHeapExhaustion } from '../system/heap-limit.js';
import { childEnvironment } from '../system/child-environment.js';
import { automaticFixSignal, collectFixSignals, findingCountSignal, isFindingCount } from './automatic-fix-signal.js';
import { collectRulePackFingerprint, readRulePackFingerprint } from './rule-pack-fingerprint.js';
import { isOutsideSourceSignal, sourceWatchSpawn, type SourceWatch } from '../analysis/scan-cache-sources.js';
import type { ChildRun } from '../types/checker-run.js';
import { isRecord } from '../system/is-record.js';
import { pillarNames, titleList } from './checker-names.js';
import { childBudgetEnvironment } from '../../performance/parallel/concurrency.js';
import {
  shareableWorkingTree,
  workingTreeHandoffVariable,
  workingTreeListingKind,
  workingTreeReadyKind,
} from '../system/git-inventory.js';

const invalidInputCode = 2;
const timeoutVariable = 'LOADWISE_CHECKER_TIMEOUT_MS';
// setTimeout treats larger delays as 1 millisecond.
const maxTimerMilliseconds = 2 ** 31 - 1;
const terminationGraceMilliseconds = 3000;
const leaveSignals = ['SIGINT', 'SIGTERM', 'SIGHUP'] as const;
const memoryRemedy =
  'Run fewer checkers at once with --only, or set NODE_OPTIONS=--max-old-space-size=<megabytes>, and run again.\n';

const liveChildren = new Set<ChildProcess>();
// Nested checkers inherit the outer process group so killing the wrapper also reaches its descendants.
const groupLeaders = new WeakSet<ChildProcess>();

/** The opt-in per-checker time limit, or undefined (no limit) when the variable is unset or not a positive integer. */
export function checkerTimeoutMilliseconds(env: NodeJS.ProcessEnv = process.env): number | undefined {
  const text = env[timeoutVariable]?.trim();
  if (!text || !/^\d+$/.test(text)) return undefined;
  const milliseconds = Number(text);
  return milliseconds > 0 ? Math.min(milliseconds, maxTimerMilliseconds) : undefined;
}

function stopChild(child: ChildProcess): void {
  if (process.platform === 'win32') {
    // Exit handlers cannot wait for a promise. Only target a live leader to avoid PID reuse.
    if (child.pid && child.exitCode === null && child.signalCode === null && !killWindowsTree(child.pid))
      child.kill('SIGKILL');
    return;
  }
  if (groupLeaders.has(child) && child.pid) {
    try {
      process.kill(-child.pid, 'SIGKILL');
      return;
    } catch {
      // The group may have exited between the signal and this cleanup.
    }
  }
  if (child.exitCode === null && child.signalCode === null) child.kill('SIGKILL');
}

/**
 * Stops a child that runs checkers of its own without leaving them behind. On POSIX a SIGKILL to the
 * direct child would orphan its checkers and skip its cleanup, so it gets SIGTERM first, which runs
 * the signal cleanup above, and SIGKILL only if it is still alive after the grace period. Windows
 * stops the whole tree at once.
 */
export function stopChildGracefully(child: ChildProcess): void {
  if (process.platform === 'win32') {
    stopChild(child);
    return;
  }
  if (child.exitCode !== null || child.signalCode !== null) {
    // The leader can exit before a descendant closes the inherited output pipes.
    if (groupLeaders.has(child)) stopChild(child);
    return;
  }
  child.kill('SIGTERM');
  // Unreferenced so a lingering child never keeps the parent alive; the parent's exit handler kills it.
  const escalation = setTimeout(() => {
    if (child.exitCode === null && child.signalCode === null) stopChild(child);
  }, terminationGraceMilliseconds).unref();
  child.once('exit', () => {
    clearTimeout(escalation);
    if (groupLeaders.has(child)) stopChild(child);
  });
}

function stopLiveChildren(): void {
  for (const child of liveChildren) stopChild(child);
}

// Node hands a signal listener the signal's name, so one function serves every leave signal.
function stopOnSignal(signal: NodeJS.Signals): void {
  stopLiveChildren();
  removeLeaveHandlers();
  // Our listener replaced Node's default exit; keep it unless another listener took over.
  if (process.listenerCount(signal) === 0) process.exit(128 + constants.signals[signal]);
}

let leaveHandlersInstalled = false;

function removeLeaveHandlers(): void {
  for (const signal of leaveSignals) process.off(signal, stopOnSignal);
  process.off('exit', stopLiveChildren);
  leaveHandlersInstalled = false;
}

export function trackCheckerChild(child: ChildProcess, detached: boolean): void {
  if (detached) groupLeaders.add(child);
  // Installing only when absent keeps repeated spawns from stacking a second listener.
  if (!leaveHandlersInstalled) {
    for (const signal of leaveSignals) process.on(signal, stopOnSignal);
    process.on('exit', stopLiveChildren);
    leaveHandlersInstalled = true;
  }
  liveChildren.add(child);
  const release = () => {
    if (!liveChildren.delete(child) || liveChildren.size) return;
    removeLeaveHandlers();
  };
  child.once('close', release);
  child.once('error', release);
}

export function overflowMessage(args: readonly string[], limitBytes = defaultMaxOutputBytes): string {
  return (
    `The ${checkerLabel(args)} printed more than ${limitBytes} bytes (${limitBytes / (1024 * 1024)} MB), the most loadwise keeps. ` +
    'Narrow the scan with --workspace, --only or --min-impact and run again.\n'
  );
}

export function timeoutMessage(args: readonly string[], limitMilliseconds: number): string {
  return (
    `The ${checkerLabel(args)} did not finish within ${limitMilliseconds} ms (${timeoutVariable}) and was stopped. ` +
    `Raise or unset ${timeoutVariable}, or narrow the scan with --workspace or --only.\n`
  );
}

/** The explanation for a child the system killed or that crashed, or undefined for the checkers' own exits (0 to 2). */
export function abnormalExitMessage(
  args: readonly string[],
  code: number | null,
  signal: NodeJS.Signals | null,
): string | undefined {
  if (signal)
    return `The ${checkerLabel(args)} was stopped by ${signal}; the system may have run out of memory. ${memoryRemedy}`;
  if (code === null || [0, 1, 2].includes(code)) return undefined;
  return `The ${checkerLabel(args)} ended unexpectedly with exit code ${code}, which can mean a crash or that the system ran out of memory. ${memoryRemedy}`;
}

// Names the checker a child ran, for messages about it.
function checkerLabel(args: readonly string[]): string {
  const withIndex = args.indexOf('--with');
  if (withIndex >= 0) return `${titleList([args[0], ...(args[withIndex + 1] ?? '').split(',')])} checkers`;
  return `${titleList([args[0]])} checker`;
}

function heapExhaustionMessage(args: readonly string[], heapFlags: readonly string[]): string {
  return (
    `The ${checkerLabel(args)} ran out of memory (allowed ${allowedHeapMegabytes(heapFlags)} MB). ` +
    'Raise the limit with NODE_OPTIONS=--max-old-space-size=<megabytes> and run again.\n'
  );
}

function abortedMessage(args: readonly string[]): string {
  return `The ${checkerLabel(args)} was stopped because the run was aborted.\n`;
}

export function spawnChecker(
  args: readonly string[],
  cwd: string,
  receiveFingerprint?: (fingerprint: string) => void,
  sourceWatch?: SourceWatch,
  signal?: AbortSignal,
  workingTreeListing?: { directory: string; stdout: string },
): Promise<ChildRun> {
  return new Promise<ChildRun>((resolve) => {
    if (signal?.aborted) {
      resolve({ code: invalidInputCode, stdout: '', stderr: abortedMessage(args) });
      return;
    }
    // The parent owns the review and its scope, including when several checkers run in child
    // processes.
    const heapFlags = childHeapFlags();
    const isPillarChild = pillarNames.includes(args[0]);
    const collect = isPillarChild && !args.includes('--json');
    const watching = sourceWatch && sourceWatchSpawn(sourceWatch);
    const handoff = shareableWorkingTree(args[0], cwd, workingTreeListing);
    const ipc = Boolean(collect || receiveFingerprint || watching || handoff);
    const detached = process.platform !== 'win32' && process.env[checkerGroupVariable] !== '1';
    const child = spawn(process.execPath, [...heapFlags, ...(watching?.execArgv ?? []), cliEntryPath, ...args], {
      cwd,
      detached,
      windowsHide: true,
      stdio: ['ignore', 'pipe', 'pipe', ipc ? 'ipc' : 'ignore'],
      env: childEnvironment({
        ...watching?.env,
        [checkerGroupVariable]: '1',
        LOADWISE_AGENT: '0',
        NO_COLOR: '1',
        FORCE_COLOR: '0',
        // Only checker children carry the variable; a `check` run started here is a parent that reports notes.
        [collectFixSignals]: isPillarChild ? (collect ? '1' : '0') : undefined,
        [collectRulePackFingerprint]: receiveFingerprint ? '1' : '0',
        [workingTreeHandoffVariable]: handoff ? '1' : undefined,
        // Checkers started side by side split the cores and memory their worker threads may use.
        ...childBudgetEnvironment(),
      }),
    });
    trackCheckerChild(child, detached);
    // Preserve the first cancellation reason while the checker drains its pipes and closes.
    let stopReason: string | undefined;
    const stop = (reason: string) => {
      if (stopReason) return;
      stopReason = reason;
      stopChildGracefully(child);
    };
    const stopOnAbort = () => stop(abortedMessage(args));
    signal?.addEventListener('abort', stopOnAbort, { once: true });
    const output = new ChildOutput();
    const diagnostics = new ChildOutput();
    // A `check` wrapper would time out before its own checkers, which inherit the variable, and lose their reports.
    const timeoutMilliseconds = isPillarChild ? checkerTimeoutMilliseconds() : undefined;
    const timer =
      timeoutMilliseconds === undefined
        ? undefined
        : setTimeout(() => stop(timeoutMessage(args, timeoutMilliseconds)), timeoutMilliseconds);
    let hasAutomaticFixes = false;
    let findingCount: number | undefined;
    child.on('message', (message) => {
      if (message === automaticFixSignal) hasAutomaticFixes = true;
      if (isRecord(message) && message.kind === findingCountSignal && isFindingCount(message.count))
        findingCount = message.count;
      const fingerprint = readRulePackFingerprint(message);
      if (fingerprint !== undefined) receiveFingerprint?.(fingerprint);
      if (isOutsideSourceSignal(message)) sourceWatch?.onOutsideSource();
      sourceWatch?.onMessage?.(message);
      if (
        handoff &&
        workingTreeListing &&
        isRecord(message) &&
        message.kind === workingTreeReadyKind &&
        child.connected
      ) {
        child.send(
          {
            kind: workingTreeListingKind,
            directory: workingTreeListing.directory,
            stdout: workingTreeListing.stdout,
          },
          undefined,
          undefined,
          () => undefined,
        );
      }
    });
    child.stdout?.setEncoding('utf8').on('data', (text: string) => {
      if (!stopReason && output.append(text)) stop(overflowMessage(args));
    });
    child.stderr?.setEncoding('utf8').on('data', (text: string) => {
      diagnostics.append(text);
    });
    child.on('error', (error: Error) => {
      clearTimeout(timer);
      signal?.removeEventListener('abort', stopOnAbort);
      resolve({ code: invalidInputCode, stdout: '', stderr: diagnostics.value + error.message + '\n' });
    });
    child.on('close', (code, exitSignal) => {
      clearTimeout(timer);
      signal?.removeEventListener('abort', stopOnAbort);
      const stderr = diagnostics.value;
      if (stopReason) {
        resolve({ code: invalidInputCode, stdout: '', stderr: stderr + stopReason });
        return;
      }
      if (isHeapExhaustion({ code, signal: exitSignal, stderr })) {
        resolve({ code: invalidInputCode, stdout: '', stderr: heapExhaustionMessage(args, heapFlags) });
        return;
      }
      const abnormalExit = abnormalExitMessage(args, code, exitSignal);
      resolve({
        code: code ?? invalidInputCode,
        stdout: output.value,
        stderr: abnormalExit ? stderr + abnormalExit : stderr,
        ...(hasAutomaticFixes && { hasAutomaticFixes: true }),
        ...(findingCount !== undefined && { findingCount }),
      });
    });
  });
}
