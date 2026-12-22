// What the Go check leaves for the Node launcher once it has printed: engine/internal/checkrun/launcher.go writes it.
import fs from 'node:fs';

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
export async function handleLauncherRequest(file: string, argv: readonly string[], checkStartedAt: number) {
  const request: LauncherRequest = JSON.parse(fs.readFileSync(file, 'utf8'));
  if (request.crashReport) await sendCrashReport(argv);
  if (request.editorHint) await printEditorHint(request.editorHint, checkStartedAt);
}
