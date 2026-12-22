// `loadwise check`: runs the selected pillars in parallel, then prints their reports and merges their exit codes.
import path from 'node:path';
import { conventionalProjects } from './conventional-projects.js';
import { parseCheckArgs } from './check-args.js';
import { configFileName, loadConfig } from './config.js';
import { isRecord } from './system/is-record.js';
import { realTarget } from './system/real-target.js';
import { runPillar, runPillars } from './reporting/pillar-runners.js';
import { noSourceConfigReason } from './reporting/checker-names.js';
import { resolveBaselineFile } from './reporting/baseline.js';
import { renderReports } from './formats/index.js';
import type { Finding } from './types.js';
import type { BaselineFlagOptions } from './types/baseline.js';
import type { ChildRun, CheckerReport, PillarDefinition, PillarRunOptions } from './types/checker-run.js';
import type { OutputFormat, ReportCoverage, ReportEntry } from './types/report-formats.js';
import type { LoadwiseSettings } from './types/settings.js';
import type { PillarName } from './types/pillar-name.js';
import {
  configlessCoverage,
  projectConfig,
  requireCompleteConfiglessSources,
  requireCompleteWorkspaceSources,
  uncheckedWorkspaces,
} from './workspaces.js';
import { writeReviewHandoff } from './agent/review-delivery.js';
import { terminalSafe } from './system/terminal-safe.js';
import { optionArguments, quoteArgument } from './system/shell-argument.js';
import { styleSectionHeader, styleTerminalText } from './system/terminal-style.js';
import { formatCheckText } from './reporting/check-text.js';
import { explainFinding } from './reporting/confidence.js';
import { hasRequiredFindingFields } from './reporting/scan-response.js';
import { relativePosix } from './system/posix-path.js';
import { findUnusedDismissals } from './reporting/unused-dismissals.js';
import type { ReportedSite, UnusedDismissal } from './reporting/unused-dismissals.js';
import { pillarOfRule } from './rule-registry.js';
import { isAgentSession } from './agent/agent-session.js';
import { isEditorScan } from './system/environment.js';
import { skipEditorRefreshVariable } from './agent/notify-editor.js';
import { runHiddenRulesVariable } from './check-watch-process.js';
import { goEngineSelected } from './system/go-binary.js';

/** The values `loadwise check` reads from its command line. */
interface CheckValues {
  help?: boolean;
  json?: boolean;
  review?: boolean;
  watch?: boolean;
  format?: string;
  online?: boolean;
  'include-contextual'?: boolean;
  'report-unused-dismissals'?: boolean;
  staged?: boolean;
  'changed-since'?: string;
  'fail-on'?: string;
  'min-impact'?: string;
  only?: string;
  skip?: string;
  config?: string;
  ignore: string[];
  workspace: string[];
}

type CheckOptions = ReturnType<typeof parseCheckArgs>;
type CheckRun = ChildRun | undefined;

// A source checker that finds no tsconfig.json or jsconfig.json to scan with is skipped and leaves no run.
const skippedCheckerNextStep =
  'To include the skipped checkers, run loadwise from the folder that holds the tsconfig.json or jsconfig.json, or add one to the project.';
const invalidInputCode = 2;
const thresholdMetCode = 1;
const missingBaseNote =
  /^Note: (?:[^\r\n]+\(\d+,\d+\) )?File '([^'\r\n]+)' not found\. Checked with this config's own settings( and JSX enabled)? until it is installed\.\r?(?:\n|$)/gm;
const perCheckerBulkFix =
  /^Fix all: npx loadwise (?:perf|rel|maint|sec|a11y) [^\r\n]*--fix --only [0-9a-f]{12}(?:-\d+)?(?:,[0-9a-f]{12}(?:-\d+)?)*\r?\n/gm;

// Every checker gets the same absolute baseline file, so each fills its own section of it.
function baselineArgs({ baseline, writeBaseline }: BaselineFlagOptions, directory: string): string[] {
  const flag = writeBaseline ? '--write-baseline' : '--baseline';
  const option = writeBaseline ?? baseline;
  return option ? [`${flag}=${resolveBaselineFile(option, directory)}`] : [];
}

// The flags every checker accepts with the same meaning.
// Structured formats are built here from each checker's JSON report.
function sharedArgs(
  values: CheckValues,
  format: OutputFormat,
  settings: LoadwiseSettings,
  baselineOptions: BaselineFlagOptions,
  directory: string,
): string[] {
  return [
    ...(settings.filename ? ['--loadwise-config', settings.filename] : []),
    ...baselineArgs(baselineOptions, directory),
    ...(format === 'text' ? [] : ['--json']),
    ...(values['include-contextual'] ? ['--include-contextual'] : []),
    ...(values.staged ? ['--staged'] : []),
    ...(values['changed-since'] !== undefined ? optionArguments('--changed-since', values['changed-since']) : []),
    ...(values['fail-on'] !== undefined ? ['--fail-on', values['fail-on']] : []),
    ...(values['min-impact'] !== undefined ? ['--min-impact', values['min-impact']] : []),
  ];
}

// Each checker validates --ignore against its own rule ids.
function ignoreArgs(pillar: PillarDefinition, ignored: readonly string[], settings: LoadwiseSettings): string[] {
  if (!ignored.length) return [];
  const own = pillar.ruleIds();
  const projectRules = pillar.name === 'maint' ? settings.declarativeRules : undefined;
  return ignored
    .filter((ruleId) => own.has(ruleId) || projectRules?.some((rule) => rule.ruleId === ruleId))
    .flatMap((ruleId) => optionArguments('--ignore', ruleId));
}

function contractArgs(values: CheckValues, format: OutputFormat, settings: LoadwiseSettings): string[] | undefined {
  if (!values['changed-since']) return undefined;
  return [
    ...optionArguments('--changed-since', values['changed-since']),
    ...(format === 'text' ? [] : ['--json']),
    ...(settings.filename ? ['--loadwise-config', settings.filename] : []),
    ...(values['min-impact'] ? ['--min-impact', values['min-impact']] : []),
    ...values.ignore.flatMap((ruleId: string) => optionArguments('--ignore', ruleId)),
    ...values.workspace.flatMap((selector: string) => optionArguments('--workspace', selector)),
  ];
}

// Exit 2 means the checker could not run (invalid input, crash: no report) or ran, printed its
// report and also skipped files it could not analyze. Only the second has a report with findings,
// and it must be kept.
// A clean exit with unparseable output is reported through onUnreadable, so one checker's stray
// line cannot discard the other checkers' reports.
function parsedReport(run: CheckRun, confidence = false, onUnreadable?: () => void): CheckerReport | null {
  if (!run || run.notApplicable || ![0, thresholdMetCode, invalidInputCode].includes(run.code)) return null;
  let report: CheckerReport | null;
  try {
    report = JSON.parse(run.stdout);
  } catch {
    report = null;
  }
  if (!Array.isArray(report?.findings) || !report.findings.every(hasRequiredFindingFields)) {
    if (run.code !== invalidInputCode) onUnreadable?.();
    return null;
  }
  if (confidence) report.findings.forEach(explainFinding);
  return report;
}

function checkerFailed(run: CheckRun): boolean {
  return Boolean(run && run.code !== 0 && run.code !== thresholdMetCode);
}

function printSection(title: string, run: ChildRun, hideBulkFix: boolean): void {
  console.log(styleSectionHeader(title));
  const noResultNote = `No result: the ${title.toLowerCase()} checker failed (exit code ${run.code}); see the notes below.\n`;
  const text = hideBulkFix ? run.stdout.replaceAll(perCheckerBulkFix, '') : run.stdout;
  const output = styleTerminalText(formatCheckText(terminalSafe(text), undefined, title));
  process.stdout.write(checkerFailed(run) && !run.stdout.trim() ? noResultNote : output || 'Nothing to check.\n');
  process.stderr.write(terminalSafe(run.stderr));
}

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

function previewCommand({ directory, selected, values, baselineOptions }: CheckOptions): string | undefined {
  if (
    values.online ||
    values['include-contextual'] ||
    values['min-impact'] !== undefined ||
    values.ignore.length ||
    baselineOptions.baseline ||
    baselineOptions.writeBaseline
  )
    return undefined;
  const target = projectPath(directory);
  const args = [];
  if (target !== '.') args.push(target.startsWith('.') || path.isAbsolute(target) ? target : './' + target);
  if (values.only !== undefined || values.skip !== undefined)
    args.push('--only', selected.map(({ name }) => name).join(','));
  if (values.config !== undefined) args.push(...optionArguments('--config', values.config));
  for (const workspace of values.workspace) args.push(...optionArguments('--workspace', workspace));
  if (values.staged) args.push('--staged');
  else if (values.uncommitted) args.push('--uncommitted');
  else if (values['changed-since'] !== undefined)
    args.push(...optionArguments('--changed-since', values['changed-since']));
  if (args.some((arg) => /[\p{Cc}\p{Cf}]/u.test(arg))) return undefined;
  return ['npx', 'loadwise', 'fix', ...args.map(quoteArgument)].join(' ');
}

// Structured output has no room for a note, so a checker with a null report is named on stderr.
function noteMissingResults(
  selected: readonly PillarDefinition[],
  runs: readonly CheckRun[],
  reports: readonly (CheckerReport | null)[],
  unreadable: ReadonlySet<number>,
): void {
  selected.forEach((pillar: PillarDefinition, index: number) => {
    if (unreadable.has(index)) {
      process.stderr.write(`${pillar.title} checker produced unreadable output (exit ${runs[index]?.code}).\n`);
    } else if (checkerFailed(runs[index]) && !reports[index]) {
      process.stderr.write(`${pillar.title} checker produced no result (exit code ${runs[index]?.code}).\n`);
    }
  });
}

// A checker whose output could not be read (`failed`) or that exited with a code other than 0 or 1 fails the scan.
// A checker skipped for lack of a source configuration never ran: it is reported as incomplete coverage and leaves the
// exit code alone, even when named with --only; the GitHub Action's opt-in strict-coverage turns that into a failure.
function combinedExitCode(runs: readonly CheckRun[], failed: boolean): number {
  const codes = runs.flatMap((run) => (run ? [run.code] : []));
  if (failed || codes.some((code) => code !== 0 && code !== thresholdMetCode)) return invalidInputCode;
  return codes.includes(thresholdMetCode) ? thresholdMetCode : 0;
}

// Writing a baseline rewrites the one shared file, so the checkers must not do it at the same time.
async function runInSequence(
  selected: readonly PillarDefinition[],
  optionsFor: (pillar: PillarDefinition) => PillarRunOptions,
): Promise<CheckRun[]> {
  const runs: CheckRun[] = [];
  for (const pillar of selected) runs.push(await runPillar(pillar, optionsFor(pillar)));
  return runs;
}

// The source and maintainability checks can warn about the same base, with different locations.
function dedupeMissingBaseNotes(runs: readonly CheckRun[]): CheckRun[] {
  const preferred = new Map<string, string>();
  for (const run of runs) {
    if (!run?.stderr) continue;
    for (const [note, base, jsxEnabled] of run.stderr.matchAll(missingBaseNote)) {
      if (jsxEnabled || !preferred.has(base)) preferred.set(base, note);
    }
  }
  const reported = new Set<string>();
  return runs.map((run) => {
    if (!run?.stderr) return run;
    const stderr = run.stderr.replaceAll(missingBaseNote, (note: string, base: string) => {
      if (reported.has(base)) return '';
      reported.add(base);
      return preferred.get(base) ?? note;
    });
    return stderr === run.stderr ? run : { ...run, stderr };
  });
}

// A default report hides the findings of unproven rules, so the Go engine can leave those rules unrun. A run that
// lists, judges or records hidden findings, or that watches, runs them all.
function skipsHiddenRules({ values, format, baselineOptions }: CheckOptions): boolean {
  return (
    goEngineSelected() &&
    (format === 'text' || format === 'json') &&
    !values['include-contextual'] &&
    !values.confidence &&
    !values.review &&
    !values['report-unused-dismissals'] &&
    values['fail-on'] !== 'contract' &&
    !baselineOptions.baseline &&
    !baselineOptions.writeBaseline &&
    !isEditorScan() &&
    process.env[runHiddenRulesVariable] !== '1'
  );
}

async function scanCheck(
  { values, format, directory, selected, settings, baselineOptions }: CheckOptions,
  maintFlags: readonly string[] = [],
  skipHiddenRules = false,
): Promise<CheckRun[]> {
  // Relative paths keep the fix commands the checkers print short and runnable from the same
  // folder. The working directory is already resolved, so resolve the target too: otherwise a
  // symlinked parent (macOS /var -> /private/var) turns a sibling folder into a chain of "../".
  const relative = (target: string): string => relativePosix(realTarget(process.cwd()), realTarget(target)) || '.';
  const flags = sharedArgs(values, format, settings, baselineOptions, directory);
  const contractFlags = contractArgs(values, format, settings);
  const optionsFor = (pillar: PillarDefinition): PillarRunOptions => ({
    directory,
    contractFlags,
    flags: [
      ...flags,
      ...ignoreArgs(pillar, values.ignore, settings),
      ...(pillar.name === 'maint' ? maintFlags : skipHiddenRules ? ['--skip-hidden-rules'] : []),
    ],
    online: pillar.name === 'sec' && values.online,
    workspaces: values.workspace,
    relative,
  });
  const runs = baselineOptions.writeBaseline
    ? await runInSequence(selected, optionsFor)
    : await runPillars(selected, optionsFor);
  return dedupeMissingBaseNotes(runs);
}

const inferredProjectFixGuidance =
  'To apply fixes, select an individual project or declare its workspace in the root manifest.';

function usesReadOnlyProjects({ selected, directory, values }: CheckOptions): boolean {
  return (
    selected.some(({ name }) => name !== 'maint') &&
    !values.config &&
    !values.workspace.length &&
    conventionalProjects(directory).length > 0
  );
}

function requireFixCoverage(options: CheckOptions): void {
  if (options.selected.some(({ name }) => name !== 'maint') && !projectConfig(options.directory)) {
    // A package the scan skips could hold callers a fix breaks.
    requireCompleteWorkspaceSources(uncheckedWorkspaces(options.directory));
    requireCompleteConfiglessSources(options.directory);
  }
}

// Why a successful scan still left sources unread: a workspace package or nested project without a config it can use.
// Callers that judge absence (pruning a baseline, unused dismissals) refuse such a scan, as fixes do.
function sourceCoverageGap({ selected, directory }: Pick<CheckOptions, 'selected' | 'directory'>): string | undefined {
  if (!selected.some(({ name }) => name !== 'maint') || projectConfig(directory)) return;
  const unchecked = uncheckedWorkspaces(directory);
  if (unchecked.length)
    return 'workspace packages are missing a source config: ' + unchecked.map(({ name }) => name).join(', ');
  if (configlessCoverage(directory)?.skippedSources?.length)
    return `no tsconfig.json or jsconfig.json in ${directory} covers the sources under nested project configs`;
}

function hasCompleteFixCoverage(options: CheckOptions): boolean {
  try {
    requireFixCoverage(options);
    return true;
  } catch {
    // The read-only report remains useful even when a fix run cannot proceed.
    return false;
  }
}

// Each rule belongs to one checker, so a rule filter without an explicit checker list skips the checkers that cannot
// report it.
function rulesCheckOptions(options: CheckOptions, ruleIds: ReadonlySet<string>): CheckOptions {
  const owners = new Set([...ruleIds].map(pillarOfRule));
  return { ...options, selected: options.selected.filter(({ jsonKey }) => owners.has(jsonKey)) };
}

async function scanForFixes(
  checkers?: readonly string[],
  scopeArgs: readonly string[] = [],
  action?: string,
  selectedIds?: ReadonlySet<string>,
  ruleIds?: ReadonlySet<string>,
): Promise<Finding[]> {
  const parsed = parseCheckArgs(['--json', ...scopeArgs, ...(checkers ? ['--only', checkers.join(',')] : [])]);
  const options = !checkers && ruleIds ? rulesCheckOptions(parsed, ruleIds) : parsed;
  if (action) printScanScope(options, action);
  if (usesReadOnlyProjects(options)) throw new Error(inferredProjectFixGuidance);
  requireFixCoverage(options);
  // Tells maint that a fix was requested, so it builds the edits only a fix pays for, scoped to the chosen ids.
  const runs = await scanCheck(options, ['--fix-selection', selectedIds ? [...selectedIds].join(',') : 'all']);
  for (const run of runs) process.stderr.write(terminalSafe(run?.stderr ?? ''));
  const projectRoot = realTarget(options.directory);
  return options.selected.flatMap((pillar, index) => {
    if (runs[index]?.notApplicable) return [];
    if (!runs[index] && !projectConfig(options.directory)) {
      throw new Error(
        `No tsconfig.json or jsconfig.json in ${options.directory}, so the ${pillar.title} checker cannot run. Run loadwise fix from the project folder, or add a tsconfig.json or jsconfig.json there. No fixes applied.`,
      );
    }
    const report = parsedReport(runs[index]);
    if (!report || !Array.isArray(report.findings) || ![0, 1].includes(runs[index]?.code ?? invalidInputCode)) {
      throw new Error(`The ${pillar.title} scan did not complete. No fixes applied.`);
    }
    const reportRoot = pillar.findingRoot(options.directory);
    const relativeFile = (file: string) => relativePosix(projectRoot, path.resolve(reportRoot, file));
    return report.findings.map((finding: Finding) => {
      if (reportRoot === options.directory) return { ...finding, checker: pillar.name };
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
  });
}

function printCheckTextReport(options: CheckOptions, runs: readonly CheckRun[], exitCode: number): void {
  const { selected } = options;
  const hasAutomaticFixes = runs.some((run) => run?.hasAutomaticFixes);
  let complete = exitCode !== invalidInputCode && runs.every((run) => run !== undefined && run !== null);
  const readOnly = hasAutomaticFixes && usesReadOnlyProjects(options);
  let preview = hasAutomaticFixes && complete && !readOnly ? previewCommand(options) : undefined;
  if (preview && !hasCompleteFixCoverage(options)) {
    complete = false;
    preview = undefined;
  }
  let printedSection = false;
  selected.forEach((pillar, index) => {
    const run = runs[index];
    if (!run) return;
    if (printedSection) console.log();
    printedSection = true;
    // A checker that does not apply gets its own heading, so its note is not read as part of the previous section.
    if (!run.notApplicable) return printSection(pillar.title, run, Boolean(preview) || !complete);
    console.log(styleSectionHeader(pillar.title));
    process.stderr.write(terminalSafe(run.stderr));
  });
  if (preview) console.log(`\nPreview automatic fixes:\n${preview}`);
  else if (readOnly) console.log(`\n${inferredProjectFixGuidance}`);
  else if (hasAutomaticFixes && complete)
    console.log('\nUse the fix commands shown above to keep this scan’s filters.');
  else if (hasAutomaticFixes) console.log('\nResolve the incomplete scan before previewing automatic fixes.');
  else if (complete && exitCode === thresholdMetCode)
    console.log('\nReview the findings above. Run npx loadwise explain <rule-id> for rule details.');
  if (selected.length > 1 && !options.baselineOptions.writeBaseline) {
    const count = runs.reduce((sum, run) => sum + (run?.findingCount ?? 0), 0);
    const scope = complete ? '.' : ' reported (scan incomplete).';
    console.log(`\nTotal: ${count} finding${count === 1 ? '' : 's'}${scope}`);
  }
  const skippedForConfig = selected.some((_, index) => runs[index] === undefined) && !projectConfig(options.directory);
  if (skippedForConfig) console.log(`\n${skippedCheckerNextStep}`);
}

// A checker without project inputs can be unavailable even at exit code 0.
// Inapplicable checkers and successful baseline writes may omit a report.
function checkCoverage(
  runs: readonly CheckRun[],
  exitCode: number,
  { format, baselineOptions }: CheckOptions,
  reports: readonly (CheckerReport | null)[],
): 'complete' | 'incomplete' {
  if (exitCode === invalidInputCode) return 'incomplete';
  for (const [index, run] of runs.entries()) {
    if (run?.notApplicable || (baselineOptions.writeBaseline && run?.code === 0)) continue;
    const complete = format === 'text' ? run?.stdout.trim() : reports[index];
    if (!complete) return 'incomplete';
  }
  return 'complete';
}

// A second scan that also returns the findings hidden as contextual and ignores the baseline, because a comment
// dismisses a finding in either state. A checker with no report is left out, so its rules are not judged.
// A checker that exited 2 can still print a partial report, and a file it did not analyse would look like it had
// no findings. Callers that delete or judge things from absence refuse such a scan, like scanForFixes does.
function requireCompleteRun(run: CheckRun, title: string, action: string): void {
  if (run && !run.notApplicable && ![0, thresholdMetCode].includes(run.code))
    throw new Error(`The ${title} scan did not complete (exit code ${run.code}). ${action}`);
}

async function scanUnusedDismissals(options: CheckOptions): Promise<UnusedDismissal[]> {
  const { directory, selected, values } = options;
  const gap = sourceCoverageGap(options);
  if (gap) {
    process.stderr.write(terminalSafe(`Unused dismissals were not checked: ${gap}.\n`));
    return [];
  }
  const runs = await scanCheck({
    ...options,
    format: 'json',
    baselineOptions: {},
    values: { ...values, 'include-contextual': true },
  });
  const selectedPillars: PillarName[] = [];
  const sites: ReportedSite[] = [];
  selected.forEach((pillar, index) => {
    requireCompleteRun(runs[index], pillar.title, 'Unused dismissals were not checked.');
    const report = parsedReport(runs[index]);
    if (!report) {
      process.stderr.write(`Unused dismissals of ${pillar.title} rules were not checked: no ${pillar.title} report.\n`);
      return;
    }
    selectedPillars.push(pillar.jsonKey);
    const root = pillar.findingRoot(directory);
    for (const { ruleId, file, line } of report.findings) {
      if (file !== undefined && line !== undefined) sites.push({ ruleId, file: path.resolve(root, file), line });
    }
  });
  return findUnusedDismissals({
    directory,
    settings: options.settings,
    selectedPillars,
    ignoredRules: values.ignore,
    sites,
  });
}

function printUnusedDismissals(unused: readonly UnusedDismissal[], write: (line: string) => void): void {
  write(styleSectionHeader('Unused dismissals'));
  for (const { file, line, ruleId, message } of unused) write(terminalSafe(`${file}:${line}  ${ruleId}  ${message}`));
}

type ScanRuns = Awaited<ReturnType<typeof scanCheck>>;
type ParsedReports = (CheckerReport | null)[];

async function runWatchedCheck(args: readonly string[], options: CheckOptions): Promise<number> {
  const { values, format, directory } = options;
  const { watchCheck } = await import('./check-watch.js');
  const endOfOptions = args.indexOf('--');
  const scanArgs = args.filter(
    (argument, index) => argument !== '--watch' || (endOfOptions !== -1 && index > endOfOptions),
  );
  const inputFiles = [
    options.settings.filename ?? path.join(directory, configFileName),
    options.baselineOptions.baseline && resolveBaselineFile(options.baselineOptions.baseline, directory),
  ];
  let validInheritedFiles: readonly string[] = [];
  return watchCheck({
    args: scanArgs,
    directory,
    format: format === 'json' || format === 'editor' ? format : 'text',
    dependencyFiles: inputFiles.filter((item): item is string => typeof item === 'string'),
    inheritedConfigFiles: () => {
      const attempted: string[] = [];
      try {
        loadConfig({ directory, explicit: values.config, onParent: (filename) => attempted.push(filename) });
        validInheritedFiles = attempted;
        return attempted;
      } catch {
        // Preserve the last valid chain and keep watching new parents so their repair triggers a scan.
        return [...validInheritedFiles, ...attempted];
      }
    },
  });
}

function collectReports(
  options: CheckOptions,
  runs: ScanRuns,
  parsedReports: ParsedReports,
  unreadable: ReadonlySet<number>,
): { reports: Record<string, ChildRun | CheckerReport | null>; coverage: Record<string, ReportCoverage> } {
  const { format, selected } = options;
  const reports: Record<string, ChildRun | CheckerReport | null> = {};
  const coverage: Record<string, ReportCoverage> = {};
  selected.forEach(({ jsonKey }, index) => {
    const run = runs[index];
    if (run?.notApplicable) {
      reports[jsonKey] = null;
      coverage[jsonKey] = { status: 'not-applicable', reason: run.notApplicable };
      return;
    }
    if (!run) {
      reports[jsonKey] = null;
      coverage[jsonKey] = { status: 'incomplete', reason: noSourceConfigReason };
      return;
    }
    reports[jsonKey] =
      format === 'text' ? { code: run.code, stdout: run.stdout, stderr: run.stderr } : parsedReports[index];
    if (format !== 'text' && (checkerFailed(run) || unreadable.has(index)))
      coverage[jsonKey] = { status: 'incomplete', exitCode: Math.max(run.code, invalidInputCode) };
  });
  return { reports, coverage };
}

function shouldOfferEditorSetup(): boolean {
  return (
    Boolean(process.stdout.isTTY) &&
    Boolean(process.stderr.isTTY) &&
    !process.env.CI &&
    !isAgentSession() &&
    !isEditorScan() &&
    process.env[skipEditorRefreshVariable] !== '1'
  );
}

async function printEditorSetupHint(options: CheckOptions, checkStartedAt: number, exitCode: number): Promise<void> {
  if (!shouldOfferEditorSetup()) return;
  const { editorSetupHint } = await import('../editor/check-setup-hint.js');
  const showSetup = options.format === 'text' && exitCode !== invalidInputCode;
  const hint = await editorSetupHint(options.directory, process.env, checkStartedAt, showSetup);
  if (hint) console.error(hint);
}

function printStructuredReport(
  options: CheckOptions,
  formatReports: typeof renderReports,
  report: object,
  parsedReports: ParsedReports,
  coverage: Record<string, ReportCoverage>,
): void {
  const { format, directory, selected } = options;
  if (format === 'json') {
    console.log(JSON.stringify(report, null, 2));
    return;
  }
  const entries = selected.map((pillar, index): ReportEntry => ({
    pillar: pillar.jsonKey,
    root: pillar.findingRoot(directory),
    repositoryDirectory: directory,
    report: parsedReports[index],
    coverage: coverage[pillar.jsonKey],
  }));
  const output = formatReports(format, entries);
  if (output) console.log(output);
}

async function runCheck(
  args: readonly string[],
  usage?: string,
  formatReports: typeof renderReports = renderReports,
  onCoverage?: (coverage: 'complete' | 'incomplete') => void,
): Promise<number> {
  const options = parseCheckArgs(args);
  const { values, format, directory, selected } = options;
  if (values.help) {
    console.log(usage);
    return 0;
  }
  if (values.watch) return runWatchedCheck(args, options);
  if (format === 'text') printScanScope(options);
  const checkStartedAt = Date.now();
  const runs = await scanCheck(options, [], skipsHiddenRules(options));
  const unreadable = new Set<number>();
  const parsedReports =
    format === 'text'
      ? []
      : runs.map((run, index) => {
          // A successful baseline write sends its confirmation to stderr instead of printing a report.
          if (options.baselineOptions.writeBaseline && run?.code === 0 && !run.stdout.trim()) return null;
          return parsedReport(run, values.confidence, () => unreadable.add(index));
        });
  const unusedDismissals = values['report-unused-dismissals'] ? await scanUnusedDismissals(options) : [];
  const scanExitCode = combinedExitCode(runs, unreadable.size > 0);
  // A stale dismissal is a finding, so it meets the threshold like any other.
  const exitCode = scanExitCode === 0 && unusedDismissals.length > 0 ? thresholdMetCode : scanExitCode;
  onCoverage?.(checkCoverage(runs, exitCode, options, parsedReports));
  const { reports, coverage } = collectReports(options, runs, parsedReports, unreadable);
  const withDismissals = values['report-unused-dismissals'] ? { ...reports, unusedDismissals } : reports;
  const report = Object.keys(coverage).length ? { ...withDismissals, _coverage: coverage } : withDismissals;
  if (format === 'text') {
    printCheckTextReport(options, runs, exitCode);
    if (unusedDismissals.length) {
      console.log();
      printUnusedDismissals(unusedDismissals, (line) => console.log(line));
    }
  } else {
    if (unusedDismissals.length && format !== 'json')
      printUnusedDismissals(unusedDismissals, (line) => console.error(line));
    for (const run of runs) process.stderr.write(terminalSafe(run?.stderr ?? ''));
    noteMissingResults(selected, runs, parsedReports, unreadable);
    printStructuredReport(options, formatReports, report, parsedReports, coverage);
  }
  await printEditorSetupHint(options, checkStartedAt, exitCode);
  if (values.review)
    await writeReviewHandoff(directory, 'check', {
      format: 'json',
      args,
      report,
      exitCode,
      notes: Object.fromEntries(selected.map((pillar, index) => [pillar.jsonKey, runs[index]?.stderr || ''])),
    });
  return exitCode;
}

export {
  parseCheckArgs,
  parsedReport,
  requireCompleteRun,
  runCheck,
  scanCheck,
  scanForFixes,
  skipsHiddenRules,
  sourceCoverageGap,
};
