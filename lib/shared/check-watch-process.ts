import { spawn, spawnSync } from 'node:child_process';
import type { ChildProcess } from 'node:child_process';
import path from 'node:path';
import { setTimeout as delay } from 'node:timers/promises';
import { errorCode } from './system/error-code.js';
import { childEnvironment } from './system/child-environment.js';

// Descendants must stay in the worker's process group so a forced stop reaches the entire scan.
const checkerGroupVariable = 'LOADWISE_CHECKER_GROUP';
// Explicit opt-in to count even hidden findings, otherwise watches follow ordinary check selection.
const runHiddenRulesVariable = 'LOADWISE_INTERNAL_RUN_HIDDEN_RULES';
const shutdownMilliseconds = 3000;
const groupPollMilliseconds = 100;
const windowsTreeShutdownMilliseconds = 10_000;

function signalProcessGroup(pid: number, signal: NodeJS.Signals | 0): boolean {
  try {
    return process.kill(-pid, signal);
  } catch (error) {
    if (errorCode(error) !== 'ESRCH') throw error;
    return false;
  }
}

async function groupStopsWithin(pid: number): Promise<boolean> {
  const deadline = performance.now() + shutdownMilliseconds;
  while (signalProcessGroup(pid, 0)) {
    if (performance.now() >= deadline) return false;
    await delay(groupPollMilliseconds);
  }
  return true;
}

async function stopProcessGroup(pid: number, immediate = false): Promise<boolean> {
  if (!immediate && (!signalProcessGroup(pid, 'SIGTERM') || (await groupStopsWithin(pid)))) return true;
  // The process group can outlive its leader. Keep the original group ID for escalation.
  return !signalProcessGroup(pid, 'SIGKILL') || groupStopsWithin(pid);
}

const taskkill = path.join(process.env.SystemRoot || 'C:\\Windows', 'System32', 'taskkill.exe');
const taskkillOptions = {
  stdio: 'ignore',
  windowsHide: true,
  timeout: windowsTreeShutdownMilliseconds,
  env: childEnvironment(),
} as const;

function taskkillArgs(pid: number): string[] {
  return ['/pid', String(pid), '/t', '/f'];
}

// Reserved for process exit handlers, which cannot wait for a promise.
function killWindowsTreeSync(pid: number): boolean {
  return spawnSync(taskkill, taskkillArgs(pid), taskkillOptions).status === 0;
}

function killWindowsTree(pid: number): Promise<boolean> {
  return new Promise<boolean>((resolve) => {
    const child = spawn(taskkill, taskkillArgs(pid), taskkillOptions);
    child.once('error', () => resolve(false));
    child.once('close', (code) => resolve(code === 0));
  }).catch(() => false);
}

function expectedWatchExit(code: number | null, signal: NodeJS.Signals | null): boolean {
  return signal === null && (code === 0 || code === 1 || code === 2);
}

function exitReported(worker: ChildProcess): Promise<void> {
  if (worker.exitCode !== null || worker.signalCode !== null) return Promise.resolve();
  return new Promise((resolve) => {
    const finish = (): void => {
      clearTimeout(limit);
      worker.off('exit', finish);
      resolve();
    };
    const limit = setTimeout(finish, shutdownMilliseconds);
    worker.once('exit', finish);
  });
}

async function stopWatchWorker(worker: ChildProcess, immediate = false): Promise<boolean> {
  if (worker.pid === undefined) return true;
  if (process.platform !== 'win32') return stopProcessGroup(worker.pid, immediate);
  // The worker can exit before its pipes close. Never send taskkill a potentially recycled PID.
  if (worker.exitCode !== null || worker.signalCode !== null)
    return expectedWatchExit(worker.exitCode, worker.signalCode);
  if (await killWindowsTree(worker.pid)) return true;
  // A normal exit can race taskkill and leave it no process to stop. A busy machine reports that exit late.
  await exitReported(worker);
  return expectedWatchExit(worker.exitCode, worker.signalCode);
}

async function verifyClosedWatchWorker(pid: number | undefined, expectedExit: boolean): Promise<boolean> {
  if (pid === undefined) return true;
  // A closed Windows leader no longer identifies a tree that taskkill can verify.
  if (process.platform === 'win32') return expectedExit;
  return !signalProcessGroup(pid, 0) || stopProcessGroup(pid);
}

export {
  checkerGroupVariable,
  expectedWatchExit,
  killWindowsTree,
  killWindowsTreeSync,
  runHiddenRulesVariable,
  stopWatchWorker,
  verifyClosedWatchWorker,
};
