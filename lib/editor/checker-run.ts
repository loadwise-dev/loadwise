// Runs for the language server, read as JSON: one `loadwise check` of a folder, or one checker CLI. The check
// starts the Go engine directly, because a Node process per scan costs more than the scan itself.
import { spawn } from 'node:child_process';
import path from 'node:path';
import { fallbackExitCode, goCheck } from '../../bin/go-check.js';
import { checkerGroupVariable } from '../shared/check-watch-process.js';
import { ChildOutput } from '../shared/reporting/child-output.js';
import { stopChildGracefully, trackCheckerChild } from '../shared/reporting/spawn-checker.js';
import { errorMessage } from '../shared/system/error-code.js';
import { hasRequiredFindingFields } from '../shared/reporting/scan-response.js';
import { reportNames } from '../shared/reporting/checker-names.js';
import { isRecord } from '../shared/system/is-record.js';
import type { Pillar } from '../shared/types.js';
import type { Finding } from '../shared/types.js';

function startEditorChecker(command: string, args: readonly string[], cwd: string, env: NodeJS.ProcessEnv) {
  const detached = process.platform !== 'win32' && process.env[checkerGroupVariable] !== '1';
  const child = spawn(command, args, {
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

interface EditorProcess {
  command: string;
  args: readonly string[];
  cwd: string;
  signal: AbortSignal;
  env: NodeJS.ProcessEnv;
}

/** Runs one process to its end, or stops it when the scan is aborted or it prints too much. */
async function runEditorProcess({ command, args, cwd, signal, env }: EditorProcess) {
  signal.throwIfAborted();
  const child = startEditorChecker(command, args, cwd, env);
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
  return { code, exit: child.signalCode ?? code, stdout: output.value, stderr: diagnostics.value.trim() };
}

// A scan ends with 0, 1 (findings) or 2 (incomplete); anything else left no report to trust.
function requireScanExit({ code, exit, stderr }: Awaited<ReturnType<typeof runEditorProcess>>): void {
  if (code !== 0 && code !== 1 && code !== 2) throw new Error(stderr || 'Checker exited with ' + exit);
}

export async function readFindings(
  script: string,
  args: readonly string[],
  cwd: string,
  signal: AbortSignal,
  env: NodeJS.ProcessEnv,
): Promise<{ findings: Finding[]; coverageNote?: string }> {
  const run = { command: process.execPath, args: [script, ...args, '--json'], cwd, signal, env };
  const result = await runEditorProcess(run);
  requireScanExit(result);
  const { code, stdout, stderr } = result;
  try {
    const findings = parseFindings(stdout);
    return code === 2
      ? { findings, coverageNote: stderr || 'The checker reported incomplete coverage.' }
      : { findings };
  } catch (error) {
    throw new Error(stderr || errorMessage(error), { cause: error });
  }
}

/** One checker's part of a check: no findings when it did not apply or left no report. */
export interface CheckerOutcome {
  checker: Pillar;
  findings?: Finding[];
  /** It failed or skipped input, so its findings may be short. */
  incomplete: boolean;
}

interface FolderCheck {
  cli: string;
  /** The server's own CLI. Only its engine is started directly; another install runs as its CLI. */
  defaultCli: string;
  root: string;
  checkers: readonly Pillar[];
  signal: AbortSignal;
  env: NodeJS.ProcessEnv;
}

// An engine that cannot be resolved is reported by the CLI, which resolves it the same way.
function directEngine({ cli, defaultCli, root }: FolderCheck, args: readonly string[]) {
  if (path.resolve(cli) !== path.resolve(defaultCli)) return;
  try {
    return goCheck(args, process.env, path.dirname(cli), root);
  } catch {
    return;
  }
}

async function runCheckProcess(check: FolderCheck, args: readonly string[]) {
  const { cli, root, signal, env } = check;
  const engine = directEngine(check, args);
  if (engine) {
    try {
      const run = { command: engine.binary, args: engine.args, cwd: root, signal, env: { ...env, ...engine.env } };
      const result = await runEditorProcess(run);
      if (result.code !== fallbackExitCode) return result;
    } catch (error) {
      // Only an engine that never started is replaced; a failed scan is reported.
      if (signal.aborted || !(error instanceof Error && 'syscall' in error)) throw error;
    }
  }
  return runEditorProcess({ command: process.execPath, args: [cli, ...args], cwd: root, signal, env });
}

function checkerOutcome(report: Record<string, unknown>, checker: Pillar): CheckerOutcome {
  const key = reportNames[checker];
  const entry = report[key];
  const coverage = isRecord(report._coverage) ? report._coverage[key] : undefined;
  // A checker without a source config, or that does not apply, has no exit code: nothing failed.
  const incomplete = isRecord(coverage) && typeof coverage.exitCode === 'number';
  if (entry === null) return { checker, incomplete };
  if (!isRecord(entry) || !isFindingsList(entry.findings))
    throw new Error('Checker returned an invalid findings report.');
  return { checker, findings: entry.findings, incomplete };
}

/** One `loadwise check` of the folder for the chosen checkers. */
export async function runFolderCheck(check: FolderCheck): Promise<{ outcomes: CheckerOutcome[]; notes: string }> {
  const args = ['check', '.', '--only', check.checkers.join(','), '--json'];
  const result = await runCheckProcess(check, args);
  requireScanExit(result);
  const { stdout, stderr } = result;
  try {
    const report: unknown = JSON.parse(stdout);
    if (!isRecord(report)) throw new Error('Checker returned an invalid findings report.');
    return { outcomes: check.checkers.map((checker) => checkerOutcome(report, checker)), notes: stderr };
  } catch (error) {
    throw new Error(stderr || errorMessage(error), { cause: error });
  }
}
