// What the Go check leaves for the Node launcher once it has printed: engine/internal/checkrun/launcher.go writes it.
// Only node: built-ins are imported up front, since bin/go-check.ts loads this module before every Go run.
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';

interface LauncherRequest {
  editorHint?: { directory: string; showSetup: boolean };
  crashReport?: boolean;
}

// The report names the command only; the failure's text is on stderr and never leaves the machine.
async function sendCrashReport(argv: readonly string[]): Promise<void> {
  const { reportCrash, resolveCrashReportTarget } = await import('./sentry.js');
  const target = resolveCrashReportTarget({ flagEnabled: argv.includes('--report-crashes') });
  if (!target) return;
  const failure = new Error('The Go check failed.');
  // The stack would only name this file.
  failure.stack = undefined;
  if (await reportCrash(failure, argv[0], target))
    console.error('Sent a crash report with Loadwise diagnostic metadata.');
}

async function printEditorHint(
  { directory, showSetup }: NonNullable<LauncherRequest['editorHint']>,
  checkStartedAt: number,
): Promise<void> {
  const { editorSetupHint } = await import('../../editor/check-setup-hint.js');
  const hint = await editorSetupHint(directory, process.env, checkStartedAt, showSetup);
  if (hint) console.error(hint);
}

/** Does what the check that started at `checkStartedAt` wrote into `file`. */
async function handleLauncherRequest(file: string, argv: readonly string[], checkStartedAt: number) {
  const request: LauncherRequest = JSON.parse(fs.readFileSync(file, 'utf8'));
  if (request.crashReport) await sendCrashReport(argv);
  if (request.editorHint) await printEditorHint(request.editorHint, checkStartedAt);
}

// Whether the run could leave the launcher something to do: the editor setup hint needs a terminal, a crash report the
// user's opt-in.
function mayAskTheLauncher(argv: readonly string[]): boolean {
  const interactive = Boolean(process.stdout.isTTY && process.stderr.isTTY) && !process.env.CI;
  const reports = process.env.LOADWISE_CRASH_REPORTS;
  return (
    interactive ||
    reports === '1' ||
    reports === 'true' ||
    Boolean(process.env.LOADWISE_SENTRY_DSN) ||
    argv.includes('--report-crashes')
  );
}

/**
 * Runs the engine for the command line `argv` through `run`, which starts it with `variables`, then does what the engine
 * asked the launcher for.
 */
async function withLauncherRequest<Result>(
  argv: readonly string[],
  variables: NodeJS.ProcessEnv,
  run: (variables: NodeJS.ProcessEnv) => Promise<Result>,
): Promise<Result> {
  if (!mayAskTheLauncher(argv)) return run(variables);
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-launcher-'));
  const file = path.join(directory, 'request.json');
  try {
    const startedAt = Date.now();
    const result = await run({ ...variables, LOADWISE_LAUNCHER_REQUEST: file });
    if (fs.existsSync(file)) await handleLauncherRequest(file, argv, startedAt);
    return result;
  } finally {
    fs.rmSync(directory, { recursive: true, force: true });
  }
}

export { handleLauncherRequest, withLauncherRequest };
