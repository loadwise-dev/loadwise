import { spawn, type ChildProcess } from 'node:child_process';
import { constants } from 'node:os';
import { ChildOutput, defaultMaxOutputBytes } from './child-output.js';
import { checkerGroupVariable, killWindowsTree, killWindowsTreeSync } from '../check-watch-process.js';
import { cliEntryPath } from '../package-root.js';
import { cliEnvironment } from '../system/child-environment.js';
import type { ChildRun } from '../types/checker-run.js';
import { titleList } from './checker-names.js';

const invalidInputCode = 2;
const terminationGraceMilliseconds = 3000;
const leaveSignals = ['SIGINT', 'SIGTERM', 'SIGHUP'] as const;
const memoryRemedy = 'Run fewer checkers at once with --only and run again.\n';

const liveChildren = new Set<ChildProcess>();
// Nested checkers inherit the outer process group so killing the wrapper also reaches its descendants.
const groupLeaders = new WeakSet<ChildProcess>();

function stopChild(child: ChildProcess): void {
  if (process.platform === 'win32') {
    // Exit handlers cannot wait for a promise. Only target a live leader to avoid PID reuse.
    if (child.pid && child.exitCode === null && child.signalCode === null && !killWindowsTreeSync(child.pid))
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
    if (child.pid && child.exitCode === null && child.signalCode === null) {
      void killWindowsTree(child.pid).then((stopped) => {
        if (!stopped && child.exitCode === null && child.signalCode === null) child.kill('SIGKILL');
      });
    }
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
    'No complete report was returned. For full coverage, split the original scope by workspace or checker and verify every part. ' +
    'Narrowing with --workspace, --only or --min-impact alone only covers the selected subset.\n'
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

// Names the command a child ran, for messages about it.
function checkerLabel(args: readonly string[]): string {
  return `${titleList([args[0]])} checker`;
}

function abortedMessage(args: readonly string[]): string {
  return `The ${checkerLabel(args)} was stopped because the run was aborted.\n`;
}

/** Runs a `loadwise check` in its own process and keeps what it prints. */
export function spawnChecker(args: readonly string[], cwd: string, signal?: AbortSignal): Promise<ChildRun> {
  return new Promise<ChildRun>((resolve) => {
    if (signal?.aborted) {
      resolve({ code: invalidInputCode, stdout: '', stderr: abortedMessage(args) });
      return;
    }
    const detached = process.platform !== 'win32' && process.env[checkerGroupVariable] !== '1';
    const child = spawn(process.execPath, [cliEntryPath, ...args], {
      cwd,
      detached,
      windowsHide: true,
      stdio: ['ignore', 'pipe', 'pipe'],
      env: cliEnvironment(args, {
        [checkerGroupVariable]: '1',
        // The caller owns the review and its scope.
        LOADWISE_AGENT: '0',
        NO_COLOR: '1',
        FORCE_COLOR: '0',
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
    child.stdout.setEncoding('utf8').on('data', (text: string) => {
      if (!stopReason && output.append(text)) stop(overflowMessage(args));
    });
    child.stderr.setEncoding('utf8').on('data', (text: string) => {
      diagnostics.append(text);
    });
    child.on('error', (error: Error) => {
      signal?.removeEventListener('abort', stopOnAbort);
      resolve({ code: invalidInputCode, stdout: '', stderr: diagnostics.value + error.message + '\n' });
    });
    child.on('close', (code, exitSignal) => {
      signal?.removeEventListener('abort', stopOnAbort);
      const stderr = diagnostics.value;
      if (stopReason) {
        resolve({ code: invalidInputCode, stdout: '', stderr: stderr + stopReason });
        return;
      }
      resolve({
        code: code ?? invalidInputCode,
        stdout: output.value,
        stderr: stderr + (abnormalExitMessage(args, code, exitSignal) ?? ''),
      });
    });
  });
}
