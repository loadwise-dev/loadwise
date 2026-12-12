// `loadwise check`: runs the selected pillars in parallel, then prints their reports and merges their exit codes.
import fs from 'node:fs';
import path from 'node:path';
import { parseArgs } from 'node:util';
import { conventionalProjects } from './conventional-projects.js';
import { checkOptions } from './check-options.js';
import { configFileName, loadConfig, loadSettings } from './config.js';
import { isRecord } from './system/is-record.js';
import { runGit } from './system/git.js';
import { realTarget } from './system/real-target.js';
import { selectPillars, runPillars } from './reporting/pillars.js';
import { parseMinImpact } from './reporting/impact-levels.js';
import { extractBaselineFlags, resolveBaselineFile } from './reporting/baseline.js';
import { resolveFormat, renderReports } from './formats/index.js';
import type { Finding } from './types.js';
import type { BaselineFlagOptions } from './types/baseline.js';
import type { ChildRun, CheckerReport, PillarDefinition, PillarRunOptions } from './types/checker-run.js';
import type { OutputFormat, ReportCoverage, ReportEntry } from './types/report-formats.js';
import type { LoadwiseSettings } from './types/settings.js';
import {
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
import { isAgentSession } from './agent/agent-session.js';
import { isEditorScan } from './system/environment.js';
import { skipEditorRefreshVariable } from './agent/notify-editor.js';

/** The values `loadwise check` reads from its command line. */
interface CheckValues {
  help?: boolean;
  json?: boolean;
  review?: boolean;
  watch?: boolean;
  format?: string;
  online?: boolean;
  'include-contextual'?: boolean;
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

const invalidInputCode = 2;
const thresholdMetCode = 1;
const missingBaseNote =
  /^Note: (?:[^\r\n]+\(\d+,\d+\) )?File '([^'\r\n]+)' not found\. Checked with this config's own settings( and JSX enabled)? until it is installed\.\r?(?:\n|$)/gm;
const perCheckerBulkFix =
  /^Fix all: npx loadwise (?:perf|rel|maint|sec|a11y) [^\r\n]*--fix --only [0-9a-f]{12}(?:-\d+)?(?:,[0-9a-f]{12}(?:-\d+)?)*\r?\n/gm;

function parseCheckArgs(args: readonly string[]) {
  // Each checker takes --fix, so `loadwise --fix` is a natural guess; point it to the fix command instead of a parser error.
  if (args.includes('--fix')) {
    throw new Error(
      'check never changes source files. Run `loadwise fix` to preview automatic edits or `loadwise fix --apply` to apply them. Carry over the project directory, --only checker selection, --config, workspace and Git scope. Use the per-finding commands for more specialized scan filters.',
    );
  }
  const { args: checkArgs, ...baselineOptions } = extractBaselineFlags(args);
  const { values, positionals } = parseArgs({
    args: checkArgs,
    allowPositionals: true,
    options: checkOptions,
  });
  if (positionals.length > 1) throw new Error('check accepts at most one directory.');
  if (values['fail-on'] !== undefined && !['all', 'contract'].includes(values['fail-on'])) {
    throw new Error('--fail-on must be all or contract.');
  }
  parseMinImpact(values['min-impact']);
  if (values.uncommitted && (values.staged || values['changed-since'] !== undefined))
    throw new Error('Choose one of --uncommitted, --staged, or --changed-since.');
  if (values.staged && values['changed-since'] !== undefined) {
    throw new Error('Choose either --staged or --changed-since.');
  }
  const defaultJson = (values.review || values.confidence) && values.format === undefined;
  const format = resolveFormat({ format: values.format, json: values.json || defaultJson }, true);
  if (values.confidence && format !== 'json') throw new Error('--confidence requires JSON output.');
  if (values.review && format === 'text')
    throw new Error('--review cannot be combined with --format text. Use JSON or a rendered format such as markdown.');
  if (values.watch) {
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
  const directory = path.resolve(positionals[0] ?? '.');
  if (!fs.statSync(directory, { throwIfNoEntry: false })?.isDirectory())
    throw new Error('Expected a project directory.');
  if (values.uncommitted) {
    const head = runGit(directory, ['rev-parse', '--verify', '--quiet', 'HEAD^{commit}'], { useCwd: true });
    if (head.error) throw head.error;
    if (head.status !== 0) throw new Error('--uncommitted requires a Git repository with an existing HEAD commit.');
    values['changed-since'] = 'HEAD';
  }
  if (baselineOptions.baseline && baselineOptions.writeBaseline) {
    throw new Error('Choose either --baseline or --write-baseline.');
  }
  if (baselineOptions.writeBaseline && (values.staged || values['changed-since'] !== undefined)) {
    throw new Error(
      '--write-baseline records every finding; it cannot be combined with --staged, --uncommitted, or --changed-since.',
    );
  }
  const settings = loadSettings({ directory, explicit: values.config, ignore: values.ignore });
  // --only and --skip beat the config's default selection.
  const choice =
    values.only === undefined && values.skip === undefined ? { only: settings.checkers?.join(',') } : values;
  // Reliability rules were part of perf before it had its own checker, so a list written then lost them.
  if (choice === values || !settings.checkers?.includes('perf') || settings.checkers.includes('rel')) {
    return { values, format, directory, selected: selectPillars(choice), settings, baselineOptions };
  }
  console.error(
    terminalSafe(
      `Note: "checkers" in ${settings.filename} lists perf but not rel; floating promises, races, timeouts and other reliability rules now run under rel. Add "rel" to keep them.`,
    ),
  );
  return { values, format, directory, selected: selectPillars(choice), settings, baselineOptions };
}

// Every checker gets the same absolute baseline file, so each fills its own section of it.
function baselineArgs({ baseline, writeBaseline }: BaselineFlagOptions, directory: string): string[] {
  const flag = writeBaseline ? '--write-baseline' : '--baseline';
  const option = writeBaseline ?? baseline;
  return option ? [flag, resolveBaselineFile(option, directory)] : [];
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
    ...(values['changed-since'] !== undefined ? ['--changed-since', values['changed-since']] : []),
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
    .flatMap((ruleId) => ['--ignore', ruleId]);
}

function contractArgs(values: CheckValues, format: OutputFormat, settings: LoadwiseSettings): string[] | undefined {
  if (!values['changed-since']) return undefined;
  return [
    '--changed-since',
    values['changed-since'],
    ...(format === 'text' ? [] : ['--json']),
    ...(settings.filename ? ['--loadwise-config', settings.filename] : []),
    ...(values['min-impact'] ? ['--min-impact', values['min-impact']] : []),
    ...values.ignore.flatMap((ruleId: string) => ['--ignore', ruleId]),
    ...values.workspace.flatMap((selector: string) => ['--workspace', selector]),
  ];
}

// Exit 2 means the checker could not run (invalid input, crash: no report) or ran, printed its
// report and also skipped files it could not analyze. Only the second has a report with findings,
// and it must be kept.
function parsedReport(run: CheckRun, confidence = false): CheckerReport | null {
  if (!run || !run.stdout.trim() || ![0, thresholdMetCode, invalidInputCode].includes(run.code)) return null;
  let report: CheckerReport | null;
  try {
    report = JSON.parse(run.stdout);
  } catch (error) {
    if (run.code === invalidInputCode) return null;
    throw error;
  }
  if (!Array.isArray(report?.findings) || !report.findings.every(hasRequiredFindingFields)) return null;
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
): void {
  selected.forEach((pillar: PillarDefinition, index: number) => {
    if (checkerFailed(runs[index]) && !reports[index]) {
      process.stderr.write(`${pillar.title} checker produced no result (exit code ${runs[index]?.code}).\n`);
    }
  });
}

function combinedExitCode(runs: readonly CheckRun[]): number {
  const codes = runs.flatMap((run) => (run ? [run.code] : []));
  if (codes.some((code) => code !== 0 && code !== thresholdMetCode)) return invalidInputCode;
  return codes.includes(thresholdMetCode) ? thresholdMetCode : 0;
}

// Writing a baseline rewrites the one shared file, so the checkers must not do it at the same time.
async function runInSequence(
  selected: readonly PillarDefinition[],
  optionsFor: (pillar: PillarDefinition) => PillarRunOptions,
): Promise<CheckRun[]> {
  const runs: CheckRun[] = [];
  for (const pillar of selected) runs.push(await pillar.run(optionsFor(pillar)));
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

async function scanCheck(
  { values, format, directory, selected, settings, baselineOptions }: CheckOptions,
  maintFlags: readonly string[] = [],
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
    flags: [...flags, ...ignoreArgs(pillar, values.ignore, settings), ...(pillar.name === 'maint' ? maintFlags : [])],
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

function hasCompleteFixCoverage(options: CheckOptions): boolean {
  try {
    requireFixCoverage(options);
    return true;
  } catch {
    // The read-only report remains useful even when a fix run cannot proceed.
    return false;
  }
}

async function scanForFixes(
  checkers?: readonly string[],
  scopeArgs: readonly string[] = [],
  action?: string,
  selectedIds?: ReadonlySet<string>,
): Promise<Finding[]> {
  const options = parseCheckArgs(['--json', ...scopeArgs, ...(checkers ? ['--only', checkers.join(',')] : [])]);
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
    if (run.notApplicable) {
      process.stderr.write(terminalSafe(run.stderr));
      return;
    }
    if (printedSection) console.log();
    printSection(pillar.title, run, Boolean(preview) || !complete);
    printedSection = true;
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
}

// A checker without project inputs can be unavailable even at exit code 0.
// Only an explicitly inapplicable checker may omit its report.
function checkCoverage(
  runs: readonly CheckRun[],
  exitCode: number,
  format: OutputFormat,
  reports: readonly (CheckerReport | null)[],
): 'complete' | 'incomplete' {
  if (exitCode === invalidInputCode) return 'incomplete';
  for (const [index, run] of runs.entries()) {
    if (run?.notApplicable) continue;
    const result = format === 'text' ? run?.stdout.trim() : reports[index];
    if (!result) return 'incomplete';
  }
  return 'complete';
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
  if (values.watch) {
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
          loadConfig({ directory, explicit: options.values.config, onParent: (filename) => attempted.push(filename) });
          validInheritedFiles = attempted;
          return attempted;
        } catch {
          // Preserve the last valid chain and keep watching new parents so their repair triggers a scan.
          return [...validInheritedFiles, ...attempted];
        }
      },
    });
  }
  if (format === 'text') printScanScope(options);
  const checkStartedAt = Date.now();
  const runs = await scanCheck(options);
  const exitCode = combinedExitCode(runs);
  const parsedReports = format === 'text' ? [] : runs.map((run) => parsedReport(run, values.confidence));
  onCoverage?.(checkCoverage(runs, exitCode, format, parsedReports));
  const reports: Record<string, ChildRun | CheckerReport | null> = {};
  const coverage: Record<string, ReportCoverage> = {};
  selected.forEach(({ jsonKey }, index) => {
    const run = runs[index];
    if (run?.notApplicable) {
      reports[jsonKey] = null;
      coverage[jsonKey] = { status: 'not-applicable', reason: run.notApplicable };
      return;
    }
    reports[jsonKey] =
      format === 'text'
        ? ((run && { code: run.code, stdout: run.stdout, stderr: run.stderr }) ?? null)
        : parsedReports[index];
    if (format !== 'text' && run && run.code >= invalidInputCode)
      coverage[jsonKey] = { status: 'incomplete', exitCode: run.code };
  });
  const report = Object.keys(coverage).length ? { ...reports, _coverage: coverage } : reports;
  if (format === 'text') {
    printCheckTextReport(options, runs, exitCode);
  } else {
    for (const run of runs) process.stderr.write(terminalSafe(run?.stderr ?? ''));
    noteMissingResults(selected, runs, parsedReports);
    if (format === 'json') {
      console.log(JSON.stringify(report, null, 2));
    } else {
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
  }
  if (
    process.stdout.isTTY &&
    process.stderr.isTTY &&
    !process.env.CI &&
    !isAgentSession() &&
    !isEditorScan() &&
    process.env[skipEditorRefreshVariable] !== '1'
  ) {
    const { editorSetupHint } = await import('../editor/check-setup-hint.js');
    const showSetup = format === 'text' && exitCode !== invalidInputCode;
    const hint = await editorSetupHint(directory, process.env, checkStartedAt, showSetup);
    if (hint) console.error(hint);
  }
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

export { parseCheckArgs, runCheck, scanForFixes };
