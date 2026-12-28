// What the Go check leaves for the Node launcher once it has printed: engine/internal/checkrun/launcher.go writes it.
// Keep startup imports light, since bin/go-check.ts loads this module before every Go run.
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { checkCrashFlag, commandTag, crashReportOption } from '../check-options.js';

interface LauncherRequest {
  editorHint?: { directory: string; showSetup: boolean };
  crashReport?: boolean;
}

function crashFlag(argv: readonly string[]): boolean {
  return argv[0] === crashReportOption || checkCrashFlag(argv);
}

// The report names the command only; the failure's text is on stderr and never leaves the machine.
async function sendCrashReport(argv: readonly string[]): Promise<void> {
  const { reportCrash, resolveCrashReportTarget } = await import('./sentry.js');
  const target = resolveCrashReportTarget({ flagEnabled: crashFlag(argv) });
  if (!target) return;
  const failure = new Error('The Go check failed.');
  // The stack would only name this file.
  failure.stack = undefined;
  const command = commandTag(argv[0] === crashReportOption ? argv[1] : argv[0]);
  if (await reportCrash(failure, command, target))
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
    interactive || reports === '1' || reports === 'true' || Boolean(process.env.LOADWISE_SENTRY_DSN) || crashFlag(argv)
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
  let directory: string;
  try {
    directory = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-launcher-'));
  } catch {
    // The engine can run without the optional handoff.
    return run(variables);
  }
  const file = path.join(directory, 'request.json');
  try {
    const startedAt = Date.now();
    const result = await run({ ...variables, LOADWISE_LAUNCHER_REQUEST: file });
    if (fs.existsSync(file)) {
      // A partial request must not replace the scan result.
      await handleLauncherRequest(file, argv, startedAt).catch(() => undefined);
    }
    return result;
  } finally {
    try {
      fs.rmSync(directory, { recursive: true, force: true });
    } catch {
      // Preserve the engine's result even when temporary files are locked.
    }
  }
}

export { handleLauncherRequest, withLauncherRequest };
