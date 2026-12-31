import { spawn, spawnSync } from 'node:child_process';
import path from 'node:path';
import { childEnvironment } from './system/child-environment.js';

// Descendants must stay in the worker's process group so a forced stop reaches the entire scan.
const checkerGroupVariable = 'LOADWISE_CHECKER_GROUP';
const windowsTreeShutdownMilliseconds = 10_000;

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

export { checkerGroupVariable, killWindowsTree, killWindowsTreeSync };
