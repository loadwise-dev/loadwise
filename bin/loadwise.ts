#!/usr/bin/env node
import nodeModule from 'node:module';
import { commandLine, goCheck, runGoCheck, type GoCheck } from './go-check.js';
import { commandTag } from '../lib/shared/check-options.js';
import { EngineInstallError } from '../lib/shared/system/engine-binary.js';
import { crashReportsWanted } from '../lib/shared/system/launcher-request.js';
import type { UpdateCheckHandle } from '../lib/shared/system/update-check.js';

const usageExitCode = 2;
const crashReportOption = '--report-crashes';

// A missing engine, or an installed one that is not the one this release pins, stops here with its fix instead of a
// stack.
function goCheckOrExit(argv: readonly string[]): GoCheck | undefined {
  try {
    return goCheck(argv, {
      environment: process.env,
      binDirectory: import.meta.dirname,
      cwd: process.cwd(),
    });
  } catch (error) {
    if (!(error instanceof EngineInstallError)) throw error;
    console.error(error.message);
    process.exit(usageExitCode);
  }
}

// The Go engine runs every command but `--version` and `perf db`, and exits here before the CLI loads anything else.
const rawArgv = process.argv.slice(2);
let updateCheckDisabled = false;
const argv: string[] = [];
{
  let afterSeparator = false;
  for (const arg of rawArgv) {
    if (!afterSeparator && arg === '--') {
      afterSeparator = true;
      argv.push(arg);
      continue;
    }
    if (!afterSeparator && arg === '--no-update-check') {
      updateCheckDisabled = true;
      continue;
    }
    argv.push(arg);
  }
}

async function beginUpdateCheck(args: readonly string[], disabled: boolean): Promise<UpdateCheckHandle | undefined> {
  if (disabled || !process.stderr.isTTY) return undefined;
  const { shouldCheckForUpdate, startUpdateCheck } = await import('../lib/shared/system/update-check.js');
  if (!shouldCheckForUpdate(args, process.env, true, disabled)) return undefined;
  const { packageManifest } = await import('../lib/shared/package-root.js');
  return startUpdateCheck({ currentVersion: packageManifest.version });
}

if (argv.includes('help')) {
  const { words, positions } = commandLine(argv);
  const first = words[0] === crashReportOption ? 1 : 0;
  if (words[first] === 'help' && words.length <= first + 2 && !words.includes('--')) {
    // Keep trailing global options in place so a missing concurrency value stays missing.
    argv.splice(positions[words.length - 1] + 1, 0, '--help');
    argv.splice(positions[first], 1);
  }
}
const updateCheckPromise = beginUpdateCheck(argv, updateCheckDisabled);
const goCheckRun = goCheckOrExit(argv);
if (goCheckRun) {
  const exitCode = await runGoCheck(goCheckRun);
  const notice = await (await updateCheckPromise)?.finish(0);
  if (notice) console.error(notice);
  process.exit(exitCode);
}

const versionOptions = new Set(['--version', '-v']);
const unknownOptionMessage = /^Unknown option '--([^'=]+)/;
const longOptionPattern = /--[a-z][a-z0-9-]*/g;

// Replaces Node's parser text, which talks about "--" positionals, with a suggestion and a help pointer.
async function explainUnknownOption(typed: string, usage: string): Promise<Error> {
  const { nearestMatch } = await import('../lib/shared/system/nearest-match.js');
  const names = [...new Set(usage.match(longOptionPattern) ?? [])].map((option) => option.slice(2));
  const suggestion = nearestMatch(typed, names);
  const didYouMean = suggestion ? ` Did you mean --${suggestion}?` : '';
  return new Error(`Unknown option --${typed}.${didYouMean} Run loadwise perf db --help for the options.`);
}

// `perf db` stays in Node because it connects through the project's own database packages.
async function inspectDatabase(args: readonly string[]): Promise<number> {
  if (process.env.NODE_DISABLE_COMPILE_CACHE !== '1' && !nodeModule.getCompileCacheDir?.())
    nodeModule.enableCompileCache?.();
  const { run, usage } = await import('../lib/performance/db/cli.js');
  try {
    return await run([...args]);
  } catch (error) {
    const typed = error instanceof Error ? unknownOptionMessage.exec(error.message)?.[1] : undefined;
    if (typed === undefined) throw error;
    throw await explainUnknownOption(typed, usage);
  }
}

async function runInNode(args: readonly string[]): Promise<number> {
  if (versionOptions.has(args[0])) {
    if (args.length > 1) throw new Error('Usage: loadwise --version');
    const { packageManifest } = await import('../lib/shared/package-root.js');
    console.log(packageManifest.version);
    return 0;
  }
  const code = await inspectDatabase(args.slice(2));
  (await import('../lib/shared/agent/agent-session.js')).promptReview(args);
  return code;
}

async function reportFailure(error: unknown, command: string, reportCrashesFlag: boolean): Promise<void> {
  const { describeCrash, isExpectedCliError, reportCrash, resolveCrashReportTarget } =
    await import('../lib/shared/system/sentry.js');
  console.error(describeCrash(error));
  if (isExpectedCliError(error)) return;
  const target = resolveCrashReportTarget({ flagEnabled: reportCrashesFlag });
  if (!target) {
    console.error(
      'Unexpected Loadwise error. Prefix the command with --report-crashes (or set LOADWISE_CRASH_REPORTS=1) to send a crash report with Loadwise diagnostic metadata.',
    );
  } else if (await reportCrash(error, command, target)) {
    console.error('Sent a crash report with Loadwise diagnostic metadata.');
  }
}

const { words, concurrency } = commandLine(argv);
const reportCrashesFlag = words[0] === crashReportOption;
if (concurrency !== undefined) process.env.LOADWISE_CONCURRENCY = concurrency;
const commandArgs = reportCrashesFlag ? words.slice(1) : words;
const command = commandTag(commandArgs[0]);
if (crashReportsWanted(reportCrashesFlag)) {
  const { installGlobalCrashHandlers, resolveCrashReportTarget } = await import('../lib/shared/system/sentry.js');
  installGlobalCrashHandlers(command, resolveCrashReportTarget({ flagEnabled: reportCrashesFlag }));
}
try {
  process.exitCode = await runInNode(commandArgs);
  const notice = await (await updateCheckPromise)?.finish(0);
  if (notice) console.error(notice);
} catch (error) {
  await reportFailure(error, command, reportCrashesFlag);
  process.exitCode = usageExitCode;
}
