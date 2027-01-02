import path from 'node:path';
import { scanResponse } from './reporting/scan-response.js';
import { optionArguments } from './system/shell-argument.js';
import { isProjectDirectory } from './system/project-directory.js';
import type { ScanOptions, ScanResult } from '../../types/scan.js';

function scanArguments({
  checkers,
  config,
  workspace = [],
  staged,
  uncommitted,
  changedSince,
  confidence,
  includeContextual,
  minImpact,
  ignore = [],
  skip = [],
  baseline,
  reportUnusedDismissals,
  failOn,
  online,
}: ScanOptions): string[] {
  return [
    ...(checkers ? optionArguments('--only', checkers.join(',')) : []),
    ...(skip.length ? optionArguments('--skip', skip.join(',')) : []),
    ...(minImpact === undefined ? [] : optionArguments('--min-impact', minImpact)),
    ...ignore.flatMap((ruleId) => optionArguments('--ignore', ruleId)),
    // The equals form keeps a baseline path from being read as a directory.
    ...(baseline === undefined ? [] : [`--baseline=${baseline}`]),
    ...(reportUnusedDismissals ? ['--report-unused-dismissals'] : []),
    ...(failOn === undefined ? [] : optionArguments('--fail-on', failOn)),
    ...(online ? ['--online'] : []),
    ...(config === undefined ? [] : optionArguments('--config', config)),
    ...workspace.flatMap((selector) => optionArguments('--workspace', selector)),
    ...(staged ? ['--staged'] : []),
    ...(confidence ? ['--confidence'] : []),
    ...(includeContextual ? ['--include-contextual'] : []),
    ...(uncommitted ? ['--uncommitted'] : []),
    ...(changedSince === undefined ? [] : optionArguments('--changed-since', changedSince)),
  ];
}

const invalidOptionsNote =
  'Expected scan options with string paths, lists of names and boolean scope and reporting flags.';

function abortedResult(): ScanResult {
  return { status: 'incomplete', exitCode: 2, report: null, notes: 'The scan was aborted.' };
}

function invalidInput(notes: string): ScanResult {
  return { status: 'invalid-input', exitCode: 2, notes };
}

function isArgument(value: unknown): boolean {
  return typeof value === 'string' && !value.includes('\0');
}

function isArgumentList(values: unknown): boolean {
  if (!Array.isArray(values)) return false;
  // Array.every skips holes. An absent workspace selector would silently widen the scan.
  for (const value of values) if (!isArgument(value)) return false;
  return true;
}

function isAbortSignal(value: unknown): value is AbortSignal {
  return (
    typeof value === 'object' &&
    value !== null &&
    'aborted' in value &&
    typeof value.aborted === 'boolean' &&
    'addEventListener' in value &&
    typeof value.addEventListener === 'function'
  );
}

function hasInvalidShape(options: ScanOptions): boolean {
  return (
    !options ||
    typeof options !== 'object' ||
    Array.isArray(options) ||
    [options.directory, options.config, options.changedSince, options.minImpact, options.baseline, options.failOn].some(
      (value) => value !== undefined && !isArgument(value),
    ) ||
    [
      options.staged,
      options.uncommitted,
      options.confidence,
      options.includeContextual,
      options.online,
      options.reportUnusedDismissals,
    ].some((value) => value !== undefined && typeof value !== 'boolean') ||
    [options.checkers, options.workspace, options.ignore, options.skip].some(
      (values) => values !== undefined && !isArgumentList(values),
    ) ||
    (options.signal !== undefined && !isAbortSignal(options.signal))
  );
}

// The CLI rejects these combinations before running anything; fail the same way without a child process.
async function selectionError(options: ScanOptions): Promise<string | undefined> {
  if (options.workspace?.some((selector) => !selector.trim())) return '--workspace needs a name.';
  if (options.checkers !== undefined && options.skip?.length) return 'Choose either checkers or skip.';
  if (options.checkers?.length === 0) return 'checkers requires at least one checker.';
  if (options.config !== undefined && !options.config.trim()) return 'config requires a file path.';
  if (options.baseline !== undefined && !options.baseline.trim()) return 'baseline requires a file path.';
  if (options.changedSince !== undefined && !options.changedSince.trim()) return 'changedSince requires a Git ref.';
  if (options.minImpact === undefined) return undefined;
  const { parseMinImpact } = await import('./reporting/impact-levels.js');
  try {
    parseMinImpact(options.minImpact);
  } catch (error) {
    return String(error instanceof Error ? error.message : error);
  }
  return undefined;
}

async function runScan(options: ScanOptions, root: string, signal?: AbortSignal): Promise<ScanResult> {
  const args = scanArguments({
    ...options,
    config: options.config === undefined ? undefined : path.resolve(root, options.config),
    baseline: options.baseline === undefined ? undefined : path.resolve(root, options.baseline),
  });
  const { spawnChecker } = await import('./reporting/spawn-checker.js');
  const { code, stdout, stderr } = await spawnChecker(['check', '--json', ...args], root, signal);
  if (signal?.aborted) return abortedResult();
  const notes = stderr.trim();
  if (!stdout.trim()) {
    // A checker can stop before emitting JSON. Only a failed CLI argument/config check establishes invalid input.
    const { GitScopeCheckError, parseCheckArgs } = await import('./check-args.js');
    try {
      parseCheckArgs(['--json', ...args, root]);
    } catch (error) {
      if (error instanceof GitScopeCheckError)
        return { status: 'incomplete', exitCode: 2, report: null, notes: notes || error.message };
      return invalidInput(notes || String(error));
    }
    return { status: 'incomplete', exitCode: 2, report: null, notes };
  }
  return scanResponse(code, stdout, notes, options.checkers);
}

export async function scan(input: ScanOptions = {}): Promise<ScanResult> {
  if (hasInvalidShape(input)) return invalidInput(invalidOptionsNote);
  // The caller can change directories or reuse its options as soon as we yield. Keep the signal live.
  const root = path.resolve(input.directory ?? process.cwd());
  const { signal } = input;
  const options: ScanOptions = {
    checkers: input.checkers?.slice(),
    skip: input.skip?.slice(),
    ignore: input.ignore?.slice(),
    workspace: input.workspace?.slice(),
    config: input.config,
    baseline: input.baseline,
    minImpact: input.minImpact,
    staged: input.staged,
    uncommitted: input.uncommitted,
    changedSince: input.changedSince,
    confidence: input.confidence,
    includeContextual: input.includeContextual,
    reportUnusedDismissals: input.reportUnusedDismissals,
    failOn: input.failOn,
    online: input.online,
  };
  const error = await selectionError(options);
  if (error) return invalidInput(error);
  if (!(await isProjectDirectory(root))) return invalidInput('Expected a project directory.');
  if (signal?.aborted) return abortedResult();
  if (options.workspace?.length) {
    const { discoverWorkspaces } = await import('./workspaces.js');
    try {
      discoverWorkspaces(root, options.workspace, root);
    } catch (error) {
      return invalidInput(error instanceof Error ? error.message : String(error));
    }
  }
  return runScan(options, root, signal);
}
