// One run of a checker CLI for the language server, read as a JSON findings report.
import { execFile } from 'node:child_process';
import type { ExecFileOptionsWithStringEncoding } from 'node:child_process';
import { promisify } from 'node:util';
import { errorMessage } from '../shared/system/error-code.js';
import { hasRequiredFindingFields } from '../shared/reporting/scan-response.js';
import type { Finding } from '../shared/types.js';

/** A failed child process: `execFile` rejects with an Error that also carries the exit code and output. */
interface ExecFailure {
  message: string;
  code: unknown;
  stdout: string | undefined;
  stderr: string | undefined;
}

const run = promisify(execFile);
const maxReportBytes = 64 * 1024 * 1024;

function execFailureOf(error: unknown): ExecFailure {
  if (!(error instanceof Error)) throw error;
  return {
    message: error.message,
    code: 'code' in error ? error.code : undefined,
    stdout: 'stdout' in error && typeof error.stdout === 'string' ? error.stdout : undefined,
    stderr: 'stderr' in error && typeof error.stderr === 'string' ? error.stderr : undefined,
  };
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
  const options: ExecFileOptionsWithStringEncoding = {
    cwd,
    signal,
    windowsHide: true,
    maxBuffer: maxReportBytes,
    encoding: 'utf8',
    env,
  };
  let stdout: string;
  try {
    ({ stdout } = await run(process.execPath, [script, ...args, '--json'], options));
  } catch (error) {
    const failure = execFailureOf(error);
    if (failure.code !== 1 && failure.code !== 2)
      throw new Error(failure.stderr?.trim() || failure.message, { cause: error });
    // Exit 1 means findings met the exit threshold, but Node also exits 1 for a missing script or a
    // crash. Exit 2 means partial coverage or a failed invocation. Only a valid report is usable.
    let findings: Finding[];
    try {
      findings = parseFindings(failure.stdout ?? '');
    } catch (parseError) {
      throw new Error(failure.stderr?.trim() || errorMessage(parseError), { cause: error });
    }
    if (failure.code === 1) return { findings };
    return { findings, coverageNote: failure.stderr?.trim() || 'The checker reported incomplete coverage.' };
  }
  return { findings: parseFindings(stdout) };
}
