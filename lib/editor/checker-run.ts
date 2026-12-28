// Runs for the language server, read as JSON: one `loadwise check` of a folder, or one checker command. Both start
// the Go engine directly, because a Node process per scan costs more than the scan itself.
import { spawn } from 'node:child_process';
import path from 'node:path';
import { goCheck } from '../../bin/go-check.js';
import { checkerGroupVariable } from '../shared/check-watch-process.js';
import { ChildOutput } from '../shared/reporting/child-output.js';
import { stopChildGracefully, trackCheckerChild } from '../shared/reporting/spawn-checker.js';
import { errorMessage } from '../shared/system/error-code.js';
import { hasRequiredFindingFields } from '../shared/reporting/scan-response.js';
import { noSourceConfigReason, reportNames } from '../shared/reporting/checker-names.js';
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

const timeoutVariable = 'LOADWISE_CHECKER_TIMEOUT_MS';
const maxTimerMilliseconds = 2_147_483_647;
const pipeIdleMilliseconds = 3000;

// Match the Go engine's opt-in deadline, including for a custom CLI that ignores it.
function checkerTimeout(env: NodeJS.ProcessEnv): number {
  const value = env[timeoutVariable]?.trim() ?? '';
  return /^\d+$/.test(value) ? Math.min(Number(value), maxTimerMilliseconds) : 0;
}

/** A descendant can inherit a pipe, delaying close indefinitely after the checker exits. */
async function runEditorProcess({ command, args, cwd, signal, env }: EditorProcess) {
  signal.throwIfAborted();
  const child = startEditorChecker(command, args, cwd, env);
  const output = new ChildOutput();
  const diagnostics = new ChildOutput();
  let failure: Error | undefined;
  let drain: NodeJS.Timeout | undefined;
  const discardPipes = () => {
    child.stdout.destroy();
    child.stderr.destroy();
  };
  const stop = (reason: Error) => {
    if (failure) return;
    failure = reason;
    stopChildGracefully(child);
    if (child.exitCode !== null || child.signalCode !== null) discardPipes();
  };
  const abort = () => stop(new Error('Scan aborted.'));
  const limit = checkerTimeout(env);
  const deadline = limit
    ? setTimeout(() => stop(new Error(`Checker did not finish within ${limit} ms (${timeoutVariable}).`)), limit)
    : undefined;
  child.once('exit', () => {
    if (failure) return discardPipes();
    drain = setTimeout(() => stop(new Error('Checker exited with output pipes still open.')), pipeIdleMilliseconds);
  });
  const collect = (stream: ChildOutput, text: string) => {
    drain?.refresh();
    if (!failure && stream.append(text)) stop(new Error('Checker output exceeded maximum buffer size.'));
  };
  child.stdout.setEncoding('utf8').on('data', (text: string) => collect(output, text));
  child.stderr.setEncoding('utf8').on('data', (text: string) => collect(diagnostics, text));
  signal.addEventListener('abort', abort, { once: true });
  const code = await new Promise<number | null>((resolve, reject) => {
    child.once('error', reject);
    child.once('close', resolve);
  }).finally(() => {
    clearTimeout(deadline);
    clearTimeout(drain);
    signal.removeEventListener('abort', abort);
  });
  signal.throwIfAborted();
  if (failure) throw failure;
  return { code, exit: child.signalCode ?? code, stdout: output.value, stderr: diagnostics.value.trim() };
}

// A scan ends with 0, 1 (findings) or 2 (incomplete); anything else left no report to trust.
function requireScanExit({ code, exit, stderr }: Awaited<ReturnType<typeof runEditorProcess>>): void {
  if (code !== 0 && code !== 1 && code !== 2) throw new Error(stderr || 'Checker exited with ' + exit);
}

/** One checker's command on the folder, such as `perf -p tsconfig.json`. */
export async function readFindings(
  command: EditorCommand,
  args: readonly string[],
): Promise<{ findings: Finding[]; coverageNote?: string }> {
  const result = await runCliProcess(command, [...args, '--json']);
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
  missingSourceConfig?: boolean;
}

interface EditorCommand {
  cli: string;
  /** The server's own CLI. Only its engine is started directly; another install runs as its CLI. */
  defaultCli: string;
  root: string;
  signal: AbortSignal;
  env: NodeJS.ProcessEnv;
}

async function runCliProcess(command: EditorCommand, args: readonly string[]) {
  const { cli, defaultCli, root, signal, env } = command;
  const ownCli = path.resolve(cli) === path.resolve(defaultCli);
  const engine = ownCli
    ? goCheck(args, { environment: process.env, binDirectory: path.dirname(cli), cwd: root })
    : undefined;
  if (!engine) return runEditorProcess({ command: process.execPath, args: [cli, ...args], cwd: root, signal, env });
  return runEditorProcess({
    command: engine.binary,
    args: engine.args,
    cwd: root,
    signal,
    env: { ...env, ...engine.env },
  });
}

function checkerOutcome(report: Record<string, unknown>, checker: Pillar): CheckerOutcome {
  const key = reportNames[checker];
  const entry = report[key];
  const coverage = isRecord(report._coverage) ? report._coverage[key] : undefined;
  // No checker started when the source configuration was missing, so there is no exit code.
  if (entry === null && isRecord(coverage) && coverage.reason === noSourceConfigReason)
    return { checker, incomplete: true, missingSourceConfig: true };
  const incomplete = isRecord(coverage) && typeof coverage.exitCode === 'number';
  if (entry === null) return { checker, incomplete };
  if (!isRecord(entry) || !isFindingsList(entry.findings))
    throw new Error('Checker returned an invalid findings report.');
  return { checker, findings: entry.findings, incomplete };
}

/** One `loadwise check` of the folder for the chosen checkers. */
export async function runFolderCheck(
  check: EditorCommand & { checkers: readonly Pillar[] },
): Promise<{ outcomes: CheckerOutcome[]; notes: string; legacyIncomplete: boolean }> {
  const args = ['check', '.', '--only', check.checkers.join(','), '--json'];
  const result = await runCliProcess(check, args);
  requireScanExit(result);
  const { stdout, stderr } = result;
  try {
    const report: unknown = JSON.parse(stdout);
    if (!isRecord(report)) throw new Error('Checker returned an invalid findings report.');
    const outcomes = check.checkers.map((checker) => checkerOutcome(report, checker));
    // Project CLIs before 0.7 signalled incomplete coverage only through the combined exit code.
    const legacyIncomplete = result.code === 2 && !isRecord(report._coverage);
    return { outcomes, notes: stderr, legacyIncomplete };
  } catch (error) {
    throw new Error(stderr || errorMessage(error), { cause: error });
  }
}
