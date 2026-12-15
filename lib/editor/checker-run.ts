// One run of a checker CLI for the language server, read as a JSON findings report.
import { spawn } from 'node:child_process';
import { checkerGroupVariable } from '../shared/check-watch-process.js';
import { ChildOutput } from '../shared/reporting/child-output.js';
import { stopChildGracefully, trackCheckerChild } from '../shared/reporting/spawn-checker.js';
import { errorMessage } from '../shared/system/error-code.js';
import { hasRequiredFindingFields } from '../shared/reporting/scan-response.js';
import type { Finding } from '../shared/types.js';

export function startEditorChecker(args: readonly string[], cwd: string, env: NodeJS.ProcessEnv) {
  const detached = process.platform !== 'win32' && process.env[checkerGroupVariable] !== '1';
  const child = spawn(process.execPath, args, {
    cwd,
    detached,
    windowsHide: true,
    env: { ...env, [checkerGroupVariable]: '1' },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  trackCheckerChild(child, detached);
  return child;
}

export function isFindingsList(value: unknown): value is Finding[] {
  return Array.isArray(value) && value.every(hasRequiredFindingFields);
}

function parseFindings(stdout: string): Finding[] {
  const report: { findings?: unknown } | null = JSON.parse(stdout);
  if (!isFindingsList(report?.findings)) throw new Error('Checker returned an invalid findings report.');
  return report.findings;
}

export async function readFindings(
  script: string,
  args: readonly string[],
  cwd: string,
  signal: AbortSignal,
  env: NodeJS.ProcessEnv,
): Promise<{ findings: Finding[]; coverageNote?: string }> {
  signal.throwIfAborted();
  const child = startEditorChecker([script, ...args, '--json'], cwd, env);
  const output = new ChildOutput();
  const diagnostics = new ChildOutput();
  let overflow = false;
  const stop = () => stopChildGracefully(child);
  const collect = (stream: ChildOutput, text: string) => {
    if (!overflow && stream.append(text)) {
      overflow = true;
      stop();
    }
  };
  child.stdout.setEncoding('utf8').on('data', (text: string) => collect(output, text));
  child.stderr.setEncoding('utf8').on('data', (text: string) => collect(diagnostics, text));
  signal.addEventListener('abort', stop, { once: true });
  const code = await new Promise<number | null>((resolve, reject) => {
    child.once('error', reject);
    child.once('close', resolve);
  }).finally(() => signal.removeEventListener('abort', stop));
  signal.throwIfAborted();
  if (overflow) throw new Error('Checker output exceeded maximum buffer size.');
  const stderr = diagnostics.value.trim();
  if (code !== 0 && code !== 1 && code !== 2)
    throw new Error(stderr || 'Checker exited with ' + (child.signalCode ?? code));
  try {
    const findings = parseFindings(output.value);
    return code === 2
      ? { findings, coverageNote: stderr || 'The checker reported incomplete coverage.' }
      : { findings };
  } catch (error) {
    throw new Error(stderr || errorMessage(error), { cause: error });
  }
}
