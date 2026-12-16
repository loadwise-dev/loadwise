#!/usr/bin/env node
import {
  checkCrashFlag,
  checkHelpFlag,
  commandTag,
  crashReportOption,
  recognizedCommands,
} from '../lib/shared/check-options.js';
import { packageManifest } from '../lib/shared/package-root.js';
const { version } = packageManifest;
import { respawnWithLargerHeap, shouldRespawnWithLargerHeap } from '../lib/shared/system/heap-limit.js';

const usage = `Usage: loadwise [command] [options]

Start here
  loadwise check                    Scan the current project without editing it
  loadwise check --only perf        Run one checker
  loadwise fix                      Preview automatic fixes
  loadwise fix --apply              Apply automatic fixes

For local changes only
  loadwise check --uncommitted        Check changed lines and untracked files
  loadwise fix --uncommitted          Preview fixes within those changes
  loadwise fix --uncommitted --apply  Apply automatic fixes within those changes

Explore findings
  loadwise explain <rule-id>        Read about a finding's rule
  loadwise explain --list           Discover rules by checker or keyword

Command help
  loadwise check --help             Scan scope, filters, and output
  loadwise fix --help               Fix selection and review modes
  loadwise agent --help             Agent setup, reports, and MCP
  loadwise editor setup             Set up editor diagnostics (see editor --help)
  loadwise lsp [--stdio]            Start the editor language server
  loadwise report-fp --help         Report a false positive
  loadwise completion <shell>       Print Bash, Zsh, Fish or PowerShell completion

Checker help
  loadwise perf --help              Performance, databases, traces, and plans
  loadwise rel --help               Reliability, migrations, and API contracts
  loadwise maint --help             Maintainability and dependency graphs
  loadwise sec --help               Security and dependency advisories
  loadwise a11y --help              Accessibility

Running loadwise without a command runs check.
Use --version (or -v) for the installed version.
Use ${crashReportOption} before a command or with check to opt in to crash reporting.
Documentation: ${packageManifest.homepage}`;

const checkUsage = `Usage: loadwise check [directory] [options]

Scan the current directory or a project directory you supply.
The scan leaves source files untouched.

Examples
  loadwise check
  loadwise check --uncommitted
  loadwise check --only perf,rel
  loadwise check --changed-since origin/main --min-impact high

Scope and configuration
  --only <checkers>                 Run the listed checkers
  --skip <checkers>                 Run every other checker
  --workspace <name|path>           Scope the scan to a workspace (repeatable)
  --uncommitted                     Check staged, unstaged and untracked changes since HEAD
  --staged                          Check lines changed in the Git index
  --changed-since <git-ref>         Check lines changed since a Git ref
  --config <file>                   Use a different Loadwise configuration
  --watch                           Refresh the selected checkers after saves and removals
  --online                          Query OSV with lockfile package names and versions

Reports and thresholds
  --json                            Output JSON grouped by checker, with _coverage for incomplete or inapplicable checks
                                    With --watch, print one JSON snapshot per line
  --format <format>                 text, json, sarif, github, gitlab, junit, checkstyle, markdown, html, or editor
  --include-contextual              Show contextual findings and their reasons
  --confidence                      Add confidence, reasoning and verification guidance to check JSON
  --ignore <rule-id>                Hide findings for a rule (repeatable)
  --min-impact <level>              Select low, medium, high, or critical and above
  --fail-on <contract|all>          Override each checker's exit threshold
  --baseline [file]                 Report findings new since the baseline
  --write-baseline [file]           Record the current findings
  --review                          Save a structured report for agent review (defaults to JSON output)
  --report-crashes                  Opt in to reporting unexpected CLI errors

Use either --only or --skip with comma-separated checker names.
Checkers: perf, rel, maint, sec, a11y. Full names work too.
The default baseline path is loadwise-baseline.json.

Exit codes: 0 passed, 1 findings met the threshold, 2 incomplete scan or invalid input.
Keep the same directory, checker selection and Git filters when previewing fixes.
Use loadwise fix --help for fix options.`;

// Each command loads only the code it needs, so a quick `--version` or `explain` does not pay for
// the scanners.
async function main(args: readonly string[]): Promise<number> {
  const [command, ...rest] = args;
  if (command === '--version' || command === '-v') {
    if (rest.length) throw new Error('Usage: loadwise --version');
    console.log(version);
    return 0;
  }
  if (command === '--help' || command === '-h') {
    console.log(usage);
    return 0;
  }
  if (checkHelpFlag(args)) {
    console.log(checkUsage);
    return 0;
  }
  if (command === 'explain') return (await import('../lib/shared/explain.js')).runExplain(rest);
  if (command === 'report-fp') return (await import('../lib/shared/report-fp.js')).runReportFp(rest);
  if (command === 'lsp') return (await import('../lib/editor/language-server.js')).runLanguageServer(rest);
  if (command === 'editor') return (await import('../lib/editor/setup.js')).runEditor(rest);
  if (command === 'agent') return (await import('../lib/shared/agent/agent-init.js')).runAgentCommand(rest);
  if (command === 'completion')
    return (await import('../lib/shared/completion.js')).runCompletion(
      rest,
      recognizedCommands,
      checkUsage,
      crashReportOption,
    );
  return (await import('../lib/shared/cli-dispatch.js')).dispatch(args, checkUsage);
}

// perf, rel, maint, sec and a11y run in this process, whose default heap limit is too small for very large
// projects. One re-spawn with a larger limit keeps their output and exit code the same; a limit the
// user set is never replaced.
const inProcessCheckers = new Set(['perf', 'rel', 'maint', 'sec', 'a11y']);
// A help or version request scans nothing (checkers reject --version with a usage error), so it is not worth a
// second Node start-up.
const informationOptions = new Set(['--help', '-h', '--version']);
function scansProject(commandArgs: readonly string[]): boolean {
  const endOfOptions = commandArgs.indexOf('--');
  const options = endOfOptions === -1 ? commandArgs : commandArgs.slice(0, endOfOptions);
  // Only perf db may use connection variables, including a custom --url-env. Keep it in the original process.
  if (options[0] === 'perf' && options[1] === 'db') return false;
  return inProcessCheckers.has(commandArgs[0] ?? '') && !options.some((option) => informationOptions.has(option));
}
async function runMain(commandArgs: readonly string[], reportCrashesFlag: boolean): Promise<void> {
  const command = commandTag(commandArgs[0]);
  const crashReportingRequested =
    reportCrashesFlag ||
    Boolean(process.env.LOADWISE_SENTRY_DSN) ||
    process.env.LOADWISE_CRASH_REPORTS === '1' ||
    process.env.LOADWISE_CRASH_REPORTS === 'true';

  if (crashReportingRequested) {
    const { installGlobalCrashHandlers, resolveCrashReportTarget } = await import('../lib/shared/system/sentry.js');
    installGlobalCrashHandlers(command, resolveCrashReportTarget({ flagEnabled: reportCrashesFlag }));
  }

  main(commandArgs)
    .then(async (code) => {
      process.exitCode = code;
      (await import('../lib/shared/agent/agent-session.js')).promptReview(commandArgs);
    })
    .catch(async (error: unknown) => {
      const { describeCrash, isExpectedCliError, reportCrash, resolveCrashReportTarget } =
        await import('../lib/shared/system/sentry.js');
      console.error(describeCrash(error));
      if (!isExpectedCliError(error)) {
        const target = resolveCrashReportTarget({ flagEnabled: reportCrashesFlag });
        if (target) {
          const sent = await reportCrash(error, command, target);
          if (sent) {
            console.error('Sent a crash report with Loadwise diagnostic metadata.');
          }
        } else {
          console.error(
            'Unexpected Loadwise error. Prefix the command with --report-crashes (or set LOADWISE_CRASH_REPORTS=1) to send a crash report with Loadwise diagnostic metadata.',
          );
        }
      }
      process.exitCode = 2;
    });
}

const args = process.argv.slice(2);
const globalCrashFlag = args[0] === crashReportOption;
const commandArgs = globalCrashFlag ? args.slice(1) : args;
const reportCrashesFlag = globalCrashFlag || checkCrashFlag(commandArgs);
if (scansProject(commandArgs) && shouldRespawnWithLargerHeap()) {
  respawnWithLargerHeap(import.meta.filename, args);
} else {
  void runMain(commandArgs, reportCrashesFlag);
}
