// Parses and validates the `loadwise check` command line before any checker runs.
import fs from 'node:fs';
import path from 'node:path';
import { parseArgs } from 'node:util';
import { checkOptions } from './check-options.js';
import { loadSettings } from './config.js';
import { runGit } from './system/git.js';
import { selectPillars } from './reporting/pillars.js';
import { parseMinImpact } from './reporting/impact-levels.js';
import { extractBaselineFlags } from './reporting/baseline-flags.js';
import { resolveFormat } from './formats/index.js';
import type { BaselineFlagOptions } from './reporting/baseline-flags.js';
import type { OutputFormat } from './types/report-formats.js';
import type { LoadwiseSettings } from './types/settings.js';
import { terminalSafe } from './system/terminal-safe.js';
import { CliUsageError } from './system/sentry.js';

// Failure to run Git leaves the scope unknown, whereas a negative Git answer can rule it out.
class GitScopeCheckError extends Error {}

// Outside a work tree, git diff falls back to comparing two paths and prints its whole usage, so check first.
function requireWorkTree(directory: string, flag: string): void {
  const inside = runGit(directory, ['rev-parse', '--is-inside-work-tree'], { useCwd: true });
  if (inside.error) throw new GitScopeCheckError(inside.error.message, { cause: inside.error });
  if (inside.stdout.trim() === 'true') return;
  // Git's first line says why, such as a missing repository.
  const reason = inside.stderr.trim().split(/\r?\n/, 1)[0];
  throw new CliUsageError(`${flag} requires a Git repository${reason ? ` (${reason})` : ''}.`);
}

function parseCheckValues(args: string[]) {
  const { values, positionals } = parseArgs({
    args,
    allowPositionals: true,
    options: {
      ...checkOptions,
      only: { ...checkOptions.only, multiple: true },
      skip: { ...checkOptions.skip, multiple: true },
    },
  });
  return {
    positionals,
    values: { ...values, only: values.only?.join(','), skip: values.skip?.join(',') },
  };
}

type ParsedCheckValues = ReturnType<typeof parseCheckValues>['values'];

// Each checker takes --fix, so `loadwise --fix` is a natural guess; point it to the fix command instead of a parser error.
function rejectFixFlag(args: readonly string[]): void {
  const flag = args.indexOf('--fix');
  const separator = args.indexOf('--');
  if (flag < 0 || (separator >= 0 && flag > separator)) return;
  throw new Error(
    'check never changes source files. Run `loadwise fix` to preview automatic edits or `loadwise fix --apply` to apply them. Carry over the project directory, --only checker selection, --config, workspace and Git scope. Use the per-finding commands for more specialized scan filters.',
  );
}

function validateFilterFlags(values: ParsedCheckValues): void {
  if (values['fail-on'] !== undefined && !['all', 'contract'].includes(values['fail-on'])) {
    throw new Error('--fail-on must be all or contract.');
  }
  parseMinImpact(values['min-impact']);
  validateUnusedDismissalScope(values);
  if (values.uncommitted && (values.staged || values['changed-since'] !== undefined))
    throw new Error('Choose one of --uncommitted, --staged, or --changed-since.');
  if (values.staged && values['changed-since'] !== undefined) {
    throw new Error('Choose either --staged or --changed-since.');
  }
}

// Whether a comment or a baseline row is still needed is only known when the scan saw every file and every finding.
function requireFullScan(values: ParsedCheckValues, purpose: string): void {
  const narrowed =
    values.staged ||
    values.uncommitted ||
    values['changed-since'] !== undefined ||
    values.workspace.length > 0 ||
    values['min-impact'] !== undefined ||
    values.watch;
  if (narrowed)
    throw new CliUsageError(
      `${purpose} needs a full scan. Remove --staged, --uncommitted, --changed-since, --workspace, --min-impact and --watch.`,
    );
}

function validateUnusedDismissalScope(values: ParsedCheckValues): void {
  if (values['report-unused-dismissals']) requireFullScan(values, '--report-unused-dismissals');
}

function resolveCheckFormat(values: ParsedCheckValues): OutputFormat {
  if (values.tui && (values.json || values.format !== undefined || values.open || values.review || values.confidence)) {
    throw new Error('--tui cannot be combined with --json, --format, --open, --review, or --confidence.');
  }
  const defaultJson = (values.review || values.confidence) && values.format === undefined;
  const defaultHtml = values.open && values.format === undefined && !values.json && !defaultJson;
  const format = resolveFormat(
    { format: values.format ?? (defaultHtml ? 'html' : undefined), json: values.json || defaultJson },
    true,
  );
  if (values.open && format !== 'html') throw new CliUsageError('--open requires --format html.');
  if (values.confidence && format !== 'json') throw new CliUsageError('--confidence requires JSON output.');
  if (values.review && format === 'text')
    throw new Error('--review cannot be combined with --format text. Use JSON or a rendered format such as markdown.');
  return format;
}

function validateWatch(values: ParsedCheckValues, format: OutputFormat, baselineOptions: BaselineFlagOptions): void {
  if (!values.watch) return;
  if (values.tui) throw new Error('--watch cannot be combined with --tui.');
  if (values.open) throw new Error('--watch cannot be combined with --open.');
  if (
    values.review ||
    values.staged ||
    values.uncommitted ||
    values['changed-since'] !== undefined ||
    baselineOptions.writeBaseline
  )
    throw new Error('--watch cannot be combined with --review, --write-baseline, or Git change filters.');
  if (format !== 'text' && format !== 'json' && format !== 'editor')
    throw new Error('--watch supports text, JSON, and editor output.');
}

function resolveProjectDirectory(positional: string | undefined): string {
  const directory = path.resolve(positional ?? '.');
  const directoryStats = fs.statSync(directory, { throwIfNoEntry: false });
  if (!directoryStats) throw new Error(`No such project directory: ${positional ?? directory}`);
  if (!directoryStats.isDirectory())
    throw new CliUsageError(
      'Expected a project directory. Pass the folder containing the file or use loadwise check --changed-since <ref> for changed lines.',
    );
  return directory;
}

// --uncommitted becomes --changed-since HEAD once HEAD is known to exist.
function applyGitScope(directory: string, values: ParsedCheckValues): void {
  if (values.staged || values['changed-since'] !== undefined)
    requireWorkTree(directory, values.staged ? '--staged' : '--changed-since');
  if (!values.uncommitted) return;
  const head = runGit(directory, ['rev-parse', '--verify', '--quiet', 'HEAD^{commit}'], { useCwd: true });
  if (head.error) throw new GitScopeCheckError(head.error.message, { cause: head.error });
  if (head.status !== 0) throw new Error('--uncommitted requires a Git repository with an existing HEAD commit.');
  values['changed-since'] = 'HEAD';
}

function validateBaselineOptions(baselineOptions: BaselineFlagOptions, values: ParsedCheckValues): void {
  if (baselineOptions.baseline && baselineOptions.writeBaseline) {
    throw new Error('Choose either --baseline or --write-baseline.');
  }
  if (baselineOptions.writeBaseline && (values.staged || values['changed-since'] !== undefined)) {
    throw new CliUsageError(
      '--write-baseline records every finding; it cannot be combined with --staged, --uncommitted, or --changed-since.',
    );
  }
}

function selectCheckers(values: ParsedCheckValues, settings: LoadwiseSettings) {
  // --only and --skip beat the config's default selection.
  const choice =
    values.only === undefined && values.skip === undefined ? { only: settings.checkers?.join(',') } : values;
  // Reliability rules were part of perf before it had its own checker, so a list written then lost them.
  if (choice === values || !settings.checkers?.includes('perf') || settings.checkers.includes('rel')) {
    return selectPillars(choice);
  }
  console.error(
    terminalSafe(
      `Note: "checkers" in ${settings.filename} lists perf but not rel; floating promises, races, timeouts and other reliability rules now run under rel. Add "rel" to keep them.`,
    ),
  );
  return selectPillars(choice);
}

function parseCheckArgs(args: readonly string[]) {
  rejectFixFlag(args);
  const { args: checkArgs, ...baselineOptions } = extractBaselineFlags(args);
  const { values, positionals } = parseCheckValues(checkArgs);
  if (positionals.length > 1) throw new CliUsageError('check accepts at most one directory.');
  validateFilterFlags(values);
  const format = resolveCheckFormat(values);
  validateWatch(values, format, baselineOptions);
  const directory = resolveProjectDirectory(positionals[0]);
  applyGitScope(directory, values);
  validateBaselineOptions(baselineOptions, values);
  const settings = loadSettings({ directory, explicit: values.config, ignore: values.ignore, configFlag: '--config' });
  return { values, format, directory, selected: selectCheckers(values, settings), settings, baselineOptions };
}

export { GitScopeCheckError, parseCheckArgs, requireFullScan };
