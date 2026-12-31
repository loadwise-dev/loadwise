// The scan `loadwise fix` takes its findings and edits from. The Go engine answers it as `check --runs`: each
// checker's JSON report, as the checker children of `loadwise check` print them, and what the folder's layout says
// about fixing it (engine/internal/checkrun/runs.go).
import { spawn, type ChildProcessByStdio } from 'node:child_process';
import type { Readable } from 'node:stream';
import path from 'node:path';
import { parseCheckArgs } from '../check-args.js';
import { needsFixReview } from './review-fix-mode.js';
import { checkerGroupVariable } from '../check-watch-process.js';
import { hasRequiredFindingFields } from '../reporting/scan-response.js';
import { trackCheckerChild } from '../reporting/spawn-checker.js';
import { pillarOfRule } from '../rule-registry.js';
import { engineStartFailure, killedMessage, type GoCheck } from '../../../bin/go-check.js';
import { childEnvironment } from '../system/child-environment.js';
import { engineCommand } from '../system/go-binary.js';
import { withLauncherRequest } from '../system/launcher-request.js';
import { isRecord } from '../system/is-record.js';
import { relativePosix } from '../system/posix-path.js';
import { realTarget } from '../system/real-target.js';
import { CliUsageError } from '../system/sentry.js';
import { parseEngineJson } from '../system/parse-engine-json.js';
import { terminalSafe } from '../system/terminal-safe.js';
import type { Finding } from '../types.js';
import type { ChildRun, CheckerReport, PillarDefinition } from '../types/checker-run.js';

type CheckOptions = ReturnType<typeof parseCheckArgs>;

/** The checkers' runs of a scan for fixes, one for each selected checker. */
interface FixScan {
  /** Undefined for a checker skipped for lack of a source configuration. */
  runs: readonly (ChildRun | undefined)[];
  /** Whether the scanned folder has a tsconfig.json or jsconfig.json of its own. */
  hasProjectConfig: boolean;
}

/** What `check --runs` prints. */
interface EngineRuns {
  runs: (ChildRun & { checker: string })[];
  notes: string[];
  facts: { projectConfig: string; uncheckedWorkspaces: string[]; skippedSources: boolean; readOnlyProjects: boolean };
}

const completedCodes = [0, 1];
const inferredProjectFixGuidance =
  'To apply fixes, select an individual project or declare its workspace in the root manifest.';

function projectPath(directory: string): string {
  return relativePosix(realTarget(process.cwd()), realTarget(directory)) || '.';
}

function printScanScope({ directory, selected, values }: CheckOptions, action?: string): void {
  let scope = 'all files';
  if (values.staged) scope = 'staged lines';
  else if (values.uncommitted) scope = 'uncommitted changes';
  else if (values['changed-since']) scope = `changed since ${values['changed-since']}`;
  const workspace = values.workspace.length ? ` | Workspaces: ${values.workspace.join(', ')}` : '';
  const config = values.config === undefined ? '' : ` | Config: ${values.config}`;
  const scopeLine = `Scope: ${projectPath(directory)} (${scope})${workspace}${config}`;
  if (action) console.log(action);
  const printable = scopeLine.replaceAll('\r', '\\r').replaceAll('\n', '\\n').replaceAll('\t', '\\t');
  console.log(terminalSafe(printable.replaceAll(/\p{Cf}/gu, '\uFFFD')));
  console.log(`Checkers: ${selected.map(({ name }) => name).join(', ')}\n`);
}

// Each rule belongs to one checker, so a rule filter without an explicit checker list skips the checkers that cannot
// report it.
function rulesCheckOptions(options: CheckOptions, ruleIds: ReadonlySet<string>): CheckOptions {
  const owners = new Set([...ruleIds].map(pillarOfRule));
  return { ...options, selected: options.selected.filter(({ jsonKey }) => owners.has(jsonKey)) };
}

type EngineOutput = { code: number; stdout: string; stderr: string };

/** Runs the engine with `args` and keeps what it prints. */
function startEngine(args: readonly string[], variables: NodeJS.ProcessEnv = {}): Promise<EngineOutput> {
  // `checker` is the engine's own word, not one of the command line a crash report names.
  const argv = args[0] === 'checker' ? args.slice(1) : args;
  const run = engineCommand(args);
  return withLauncherRequest(argv, { ...run.env, ...variables }, (env) => captureEngine({ ...run, env }));
}

function captureEngine({ binary, args, env }: GoCheck): Promise<EngineOutput> {
  return new Promise((resolve, reject) => {
    const detached = process.platform !== 'win32' && process.env[checkerGroupVariable] !== '1';
    const failToStart = (error: NodeJS.ErrnoException) => reject(new CliUsageError(engineStartFailure(error)));
    let engine: ChildProcessByStdio<null, Readable, Readable>;
    try {
      engine = spawn(binary, args, {
        detached,
        stdio: ['ignore', 'pipe', 'pipe'],
        windowsHide: true,
        env: childEnvironment({ ...env, [checkerGroupVariable]: '1' }),
      });
    } catch (error) {
      if (!(error instanceof Error)) throw error;
      failToStart(error);
      return;
    }
    trackCheckerChild(engine, detached);
    const stdout: string[] = [];
    const stderr: string[] = [];
    engine.stdout.setEncoding('utf8').on('data', (chunk: string) => stdout.push(chunk));
    engine.stderr.setEncoding('utf8').on('data', (chunk: string) => stderr.push(chunk));
    engine.on('error', failToStart);
    engine.on('close', (code, signal) => {
      if (code === null)
        reject(new CliUsageError(signal === 'SIGKILL' ? killedMessage : `The scan was stopped by ${signal}.`));
      else resolve({ code, stdout: stdout.join(''), stderr: stderr.join('') });
    });
  });
}

// The folder's layout can leave sources unread that hold callers a fix breaks, and the scan then refuses to be one for
// fixes.
function requireFixCoverage({ directory }: CheckOptions, { facts }: EngineRuns): void {
  if (facts.readOnlyProjects) throw new CliUsageError(inferredProjectFixGuidance);
  if (facts.uncheckedWorkspaces.length)
    throw new CliUsageError(
      `Workspace packages are missing a source config: ${facts.uncheckedWorkspaces.join(', ')}. No fixes applied.`,
    );
  if (facts.skippedSources)
    throw new CliUsageError(
      `No tsconfig.json or jsconfig.json in ${directory} covers the sources under nested project configs. Run loadwise fix from the project folder, or add a tsconfig.json or jsconfig.json there. No fixes applied.`,
    );
}

// Check's own notes, without those a checker that does not apply already carries in its run.
function printEngineNotes({ notes, runs }: EngineRuns): void {
  const carried = new Set(runs.filter((run) => run.notApplicable).flatMap((run) => run.stderr.split('\n')));
  for (const note of notes) if (!carried.has(note)) process.stderr.write(terminalSafe(note + '\n'));
}

/** The checkers' runs from the Go engine. */
async function scanWithEngine(
  options: CheckOptions,
  scopeArgs: readonly string[],
  checkers: readonly string[] | undefined,
  fixSelection: string,
  repeated: boolean,
): Promise<FixScan> {
  if (!options.selected.length) return { runs: [], hasProjectConfig: true };
  const { code, stdout, stderr } = await startEngine([
    'check',
    '--runs',
    '--json',
    ...scopeArgs,
    ...(checkers ? ['--only', checkers.join(',')] : []),
    '--fix-selection',
    fixSelection,
  ]);
  // A check that ends before any checker runs prints its own error.
  if (code !== 0) throw new CliUsageError(stderr.replace(/\r?\n$/, ''));
  const report = parseEngineJson<EngineRuns>(stdout, 'the fix scan');
  requireFixCoverage(options, report);
  if (!repeated) printEngineNotes(report);
  return {
    runs: options.selected.map(({ name }) => report.runs.find(({ checker }) => checker === name)),
    hasProjectConfig: Boolean(report.facts.projectConfig),
  };
}

function completedReport(run: ChildRun | undefined): CheckerReport | undefined {
  if (!run || !completedCodes.includes(run.code)) return undefined;
  try {
    const report: CheckerReport = JSON.parse(run.stdout);
    return Array.isArray(report?.findings) && report.findings.every(hasRequiredFindingFields) ? report : undefined;
  } catch {
    return undefined;
  }
}

// A checker's findings with the checker's name and paths relative to the scanned folder, whichever folder the
// checker reported them from.
function projectFindings(pillar: PillarDefinition, report: CheckerReport, directory: string): Finding[] {
  const projectRoot = realTarget(directory);
  const reportRoot = pillar.findingRoot(directory);
  const relativeFile = (file: string) => relativePosix(projectRoot, path.resolve(reportRoot, file));
  return report.findings.map((finding: Finding) => {
    if (reportRoot === directory) return { ...finding, checker: pillar.name };
    return {
      ...finding,
      checker: pillar.name,
      ...(finding.file && { file: relativeFile(finding.file) }),
      ...(finding.trace && { trace: finding.trace.map((step) => ({ ...step, file: relativeFile(step.file) })) }),
      ...(Array.isArray(finding.related) && {
        related: finding.related.map((location: unknown) =>
          isRecord(location) && typeof location.file === 'string'
            ? { ...location, file: relativeFile(location.file) }
            : location,
        ),
      }),
      ...(finding.fix && {
        fix: {
          ...finding.fix,
          changes: finding.fix.changes.map((change) => ({ ...change, file: relativeFile(change.file) })),
          ...(finding.fix.sourceSnapshot && {
            sourceSnapshot: {
              ...finding.fix.sourceSnapshot,
              files: finding.fix.sourceSnapshot.files.map(relativeFile),
              ...(finding.fix.sourceSnapshot.membership && {
                membership: {
                  ...finding.fix.sourceSnapshot.membership,
                  root: relativeFile(finding.fix.sourceSnapshot.membership.root) || '.',
                },
              }),
            },
          }),
        },
      }),
    };
  });
}

interface FixScanRequest {
  checkers?: readonly string[];
  scopeArgs?: readonly string[];
  action?: string;
  selectedIds?: ReadonlySet<string>;
  ruleIds?: ReadonlySet<string>;
  repeated?: boolean;
}

/**
 * Scans for `loadwise fix`: every finding of the selected checkers, with the edits a fix pays for built for
 * `selectedIds` (all of them when undefined). Throws when a checker's scan is not complete, so no fix is applied on
 * a partial report. A `repeated` scan of the same folder prints no notes a second time.
 */
async function scanForFixes(request: FixScanRequest = {}): Promise<Finding[]> {
  const { checkers, scopeArgs = [], action, selectedIds, ruleIds, repeated = false } = request;
  const parsed = parseCheckArgs(['--json', ...scopeArgs, ...(checkers ? ['--only', checkers.join(',')] : [])]);
  const narrowed = !checkers && ruleIds ? rulesCheckOptions(parsed, ruleIds) : undefined;
  const options = narrowed ?? parsed;
  if (action && !repeated) printScanScope(options, action);
  const fixSelection = selectedIds ? [...selectedIds].join(',') : 'all';
  const engineCheckers = narrowed ? narrowed.selected.map(({ name }) => name) : checkers;
  const scan = await scanWithEngine(options, scopeArgs, engineCheckers, fixSelection, repeated);
  if (!repeated) for (const run of scan.runs) process.stderr.write(terminalSafe(run?.stderr ?? ''));
  return options.selected.flatMap((pillar, index) => {
    const run = scan.runs[index];
    if (run?.notApplicable) return [];
    if (!run && !scan.hasProjectConfig) {
      throw new Error(
        `No tsconfig.json or jsconfig.json in ${options.directory}, so the ${pillar.title} checker cannot run. Run loadwise fix from the project folder, or add a tsconfig.json or jsconfig.json there. No fixes applied.`,
      );
    }
    const report = completedReport(run);
    if (!report) throw new Error(`The ${pillar.title} scan did not complete. No fixes applied.`);
    return projectFindings(pillar, report, options.directory);
  });
}

// TUI safe actions name IDs to preserve the selection, not to approve a newly unsafe edit.
function requireSafeTuiFixes(
  findings: readonly Pick<Finding, 'id' | 'fixable' | 'fix'>[],
  ids: Iterable<string> | undefined,
) {
  if (process.env.LOADWISE_TUI_SAFE_ONLY !== '1') return;
  const selected = new Set(ids);
  const pending = new Set(selected);
  const stale = 'The selected safe fixes changed. Rescan and review them before applying.';
  if (!pending.size) throw new CliUsageError(stale);
  for (const { id, fixable, fix } of findings) {
    if (!id || !selected.has(id)) continue;
    if (
      !pending.delete(id) ||
      fixable === false ||
      !fix?.changes.length ||
      fix.safety !== 'safe' ||
      needsFixReview(fix)
    )
      throw new CliUsageError(stale);
  }
  if (pending.size) throw new CliUsageError(stale);
}

export { printEngineNotes, requireSafeTuiFixes, scanForFixes, startEngine };
export type { EngineRuns };
