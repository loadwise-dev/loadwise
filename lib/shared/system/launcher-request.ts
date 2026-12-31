// What the Go check leaves for the Node launcher once it has printed: engine/internal/checkrun/launcher.go writes it.
// Keep startup imports light, since bin/go-check.ts loads this module before every Go run.
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { checkCrashFlag, commandTag, crashReportOption } from '../check-options.js';

interface LauncherRequest {
  crashReport?: boolean;
}

function crashFlag(argv: readonly string[]): boolean {
  return argv[0] === crashReportOption || checkCrashFlag(argv);
}

/** Whether this run sends crash reports. Its own flag comes first, then an explicit choice, then a custom destination. */
export function crashReportsWanted(flagEnabled: boolean, env: NodeJS.ProcessEnv = process.env): boolean {
  const choice = env.LOADWISE_CRASH_REPORTS;
  if (flagEnabled || choice === '1' || choice === 'true') return true;
  return choice !== '0' && choice !== 'false' && Boolean(env.LOADWISE_SENTRY_DSN);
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

/** Does what the check wrote into `file`. */
async function handleLauncherRequest(file: string, argv: readonly string[]) {
  const request: LauncherRequest = JSON.parse(fs.readFileSync(file, 'utf8'));
  if (request.crashReport) await sendCrashReport(argv);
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
  // A crash report, which the user has to want, is all a run can ask of the launcher.
  if (!crashReportsWanted(crashFlag(argv))) return run(variables);
  let directory: string;
  try {
    directory = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-launcher-'));
  } catch {
    // The engine can run without the optional handoff.
    return run(variables);
  }
  const file = path.join(directory, 'request.json');
  try {
    // The engine only asks for a report and the launcher sends it, so it learns of the opt-in but not the destination.
    const result = await run({ ...variables, LOADWISE_CRASH_REPORTS: '1', LOADWISE_LAUNCHER_REQUEST: file });
    if (fs.existsSync(file)) {
      // A partial request must not replace the scan result.
      await handleLauncherRequest(file, argv).catch(() => undefined);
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
