import { spawn } from 'node:child_process';
import { ChildOutput } from './child-output.js';
import { cliEntryPath } from '../package-root.js';
import { allowedHeapMegabytes, childHeapFlags, isHeapExhaustion } from '../system/heap-limit.js';
import { automaticFixSignal, collectFixSignals, findingCountSignal, isFindingCount } from './automatic-fix-signal.js';
import { collectRulePackFingerprint, readRulePackFingerprint } from './rule-pack-fingerprint.js';
import { isOutsideSourceSignal, sourceWatchSpawn, type SourceWatch } from '../analysis/scan-cache-sources.js';
import type { ChildRun } from '../types/checker-run.js';
import { isRecord } from '../system/is-record.js';
import { pillarNames, titleList } from './checker-names.js';

const invalidInputCode = 2;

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

export function spawnChecker(
  args: readonly string[],
  cwd: string,
  receiveFingerprint?: (fingerprint: string) => void,
  sourceWatch?: SourceWatch,
): Promise<ChildRun> {
  return new Promise<ChildRun>((resolve) => {
    // The parent owns the review and its scope, including when several checkers run in child
    // processes.
    const heapFlags = childHeapFlags();
    const collect = pillarNames.includes(args[0]) && !args.includes('--json');
    const watching = sourceWatch && sourceWatchSpawn(sourceWatch);
    const child = spawn(process.execPath, [...heapFlags, ...(watching?.execArgv ?? []), cliEntryPath, ...args], {
      cwd,
      windowsHide: true,
      stdio: ['pipe', 'pipe', 'pipe', collect || receiveFingerprint || watching ? 'ipc' : 'ignore'],
      env: {
        ...process.env,
        ...watching?.env,
        LOADWISE_AGENT: '0',
        NO_COLOR: '1',
        FORCE_COLOR: '0',
        [collectFixSignals]: collect ? '1' : '0',
        [collectRulePackFingerprint]: receiveFingerprint ? '1' : '0',
      },
    });
    const output = new ChildOutput();
    const diagnostics = new ChildOutput();
    let overflowed = false;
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
    });
    child.stdout?.setEncoding('utf8').on('data', (text: string) => {
      if (output.append(text)) {
        overflowed = true;
        child.kill('SIGKILL');
      }
    });
    child.stderr?.setEncoding('utf8').on('data', (text: string) => {
      diagnostics.append(text);
    });
    child.on('error', (error: Error) =>
      resolve({ code: invalidInputCode, stdout: '', stderr: diagnostics.value + error.message + '\n' }),
    );
    child.on('close', (code, signal) => {
      const stderr = diagnostics.value;
      if (overflowed) {
        resolve({ code: invalidInputCode, stdout: '', stderr: stderr + 'Checker output exceeded buffer limit.\n' });
        return;
      }
      if (isHeapExhaustion({ code, signal, stderr })) {
        resolve({ code: invalidInputCode, stdout: '', stderr: heapExhaustionMessage(args, heapFlags) });
        return;
      }
      resolve({
        code: code ?? invalidInputCode,
        stdout: output.value,
        stderr,
        ...(hasAutomaticFixes && { hasAutomaticFixes: true }),
        ...(findingCount !== undefined && { findingCount }),
      });
    });
  });
}
