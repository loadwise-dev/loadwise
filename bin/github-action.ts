import fs from 'node:fs';
import path from 'node:path';
import { startEngine } from '../lib/shared/system/start-engine.js';
import { comparisonArgs, omittedFindingCount } from '../lib/shared/reporting/action-comparison.js';
import { renderReports } from '../lib/shared/formats/index.js';
import { actionLogText, actionSummary, actionText } from '../lib/shared/reporting/action-summary.js';
import { pillars, selectPillars } from '../lib/shared/reporting/pillars.js';
import { readCheckReport } from '../lib/shared/reporting/scan-response.js';
import { skippedFileCount } from '../lib/shared/reporting/exit-code-with-skips.js';
import { isPathInside } from '../lib/shared/system/path-inside.js';
import { optionArguments } from '../lib/shared/system/shell-argument.js';
import type { ReportEntry } from '../lib/shared/types/report-formats.js';

const {
  GITHUB_OUTPUT,
  GITHUB_STEP_SUMMARY,
  GITHUB_WORKSPACE,
  RUNNER_TEMP,
  LOADWISE_CHECKERS,
  LOADWISE_PATH,
  LOADWISE_CHANGED_ONLY,
  LOADWISE_SCOPE,
  LOADWISE_COUNT_EXISTING,
  LOADWISE_FAIL_ON,
  LOADWISE_STRICT_COVERAGE,
  LOADWISE_UPLOAD_SARIF,
  LOADWISE_ANNOTATIONS,
  LOADWISE_CONFIG,
  LOADWISE_BASELINE,
  LOADWISE_WORKSPACES,
  LOADWISE_SKIP,
  LOADWISE_MIN_IMPACT,
  LOADWISE_IGNORE,
  LOADWISE_INCLUDE_CONTEXTUAL,
  LOADWISE_ONLINE,
} = process.env;

type ReportEntries = readonly ReportEntry[];

function requiredEnvironment(value: string | undefined, name: string): string {
  if (!value) throw new TypeError(`${name} is not set`);
  return value;
}

function reportError(error: unknown): void {
  const message = error instanceof Error ? error.message : String(error);
  // A trusted prefix and escaped line separators keep details on one diagnostic line.
  // Escape opening brackets because the legacy runner protocol also recognizes inline commands.
  const escapedMessage = message
    .replaceAll(/[\p{Cc}\p{Zl}\p{Zp}]/gu, (character) => '\\u' + character.charCodeAt(0).toString(16).padStart(4, '0'))
    .replaceAll('[', '\\u005b');
  console.error(`Loadwise: ${escapedMessage}`);
}

const upload = LOADWISE_UPLOAD_SARIF === 'true';
const annotate = LOADWISE_ANNOTATIONS === 'true';
const incompleteScanCode = 2;
const scopes = ['auto', 'changed', 'all'];

function validateBooleanInputs(): void {
  const inputs = {
    'strict-coverage': LOADWISE_STRICT_COVERAGE,
    'count-existing': LOADWISE_COUNT_EXISTING,
    'upload-sarif': LOADWISE_UPLOAD_SARIF,
    annotations: LOADWISE_ANNOTATIONS,
    'include-contextual': LOADWISE_INCLUDE_CONTEXTUAL,
    online: LOADWISE_ONLINE,
  };
  for (const [name, value] of Object.entries(inputs)) {
    if (value !== undefined && value !== 'true' && value !== 'false') throw new Error(`${name} must be true or false.`);
  }
  validateScopeInputs();
}

// An empty changed-only keeps the default, which gates pull requests on their changed lines.
function validateScopeInputs(): void {
  if (LOADWISE_CHANGED_ONLY && LOADWISE_CHANGED_ONLY !== 'true' && LOADWISE_CHANGED_ONLY !== 'false')
    throw new Error('changed-only must be true or false.');
  if (LOADWISE_SCOPE && !scopes.includes(LOADWISE_SCOPE)) throw new Error('scope must be auto, changed or all.');
  const contradiction =
    (LOADWISE_SCOPE === 'all' && LOADWISE_CHANGED_ONLY === 'true') ||
    (LOADWISE_SCOPE === 'changed' && LOADWISE_CHANGED_ONLY === 'false');
  if (contradiction) throw new Error(`scope: ${LOADWISE_SCOPE} contradicts changed-only: ${LOADWISE_CHANGED_ONLY}.`);
}

function repeatedInput(flag: string, value = ''): string[] {
  return value
    .split(/\r?\n/)
    .map((line) => line.trim())
    .filter(Boolean)
    .flatMap((line) => optionArguments(flag, line));
}

function configFile(directory: string): string | undefined {
  return LOADWISE_CONFIG ? path.resolve(directory, LOADWISE_CONFIG) : undefined;
}

function policyArgs(directory: string): string[] {
  const args: string[] = [];
  const config = configFile(directory);
  if (config) args.push('--config', config);
  if (LOADWISE_BASELINE) args.push(`--baseline=${path.resolve(directory, LOADWISE_BASELINE)}`);
  if (LOADWISE_SKIP) args.push(...optionArguments('--skip', LOADWISE_SKIP));
  if (LOADWISE_MIN_IMPACT) args.push(...optionArguments('--min-impact', LOADWISE_MIN_IMPACT));
  if (LOADWISE_INCLUDE_CONTEXTUAL === 'true') args.push('--include-contextual');
  if (LOADWISE_ONLINE === 'true') args.push('--online');
  return [...args, ...repeatedInput('--workspace', LOADWISE_WORKSPACES), ...repeatedInput('--ignore', LOADWISE_IGNORE)];
}

async function writeSummary(filename: string, entries: ReportEntries): Promise<void> {
  try {
    await fs.promises.appendFile(filename, actionSummary(entries) + '\n');
  } catch {
    console.warn('Could not write the Loadwise job summary.');
  }
}

type Coverage = 'complete' | 'incomplete';

/** The checker and policy inputs as `loadwise check` options. */
function selectionArgs(directory: string, comparisonFlags: readonly string[]): string[] {
  return [
    ...(LOADWISE_CHECKERS ? optionArguments('--only', LOADWISE_CHECKERS) : []),
    ...comparisonFlags,
    ...(LOADWISE_FAIL_ON ? optionArguments('--fail-on', LOADWISE_FAIL_ON) : []),
    ...policyArgs(directory),
  ];
}

async function runCheck(args: readonly string[], directory: string): Promise<{ code: number; stdout: string }> {
  // The Action reports the findings itself, so an agent in the job gets no review prompt.
  const run = await startEngine(['check', ...args, '--', directory], { LOADWISE_AGENT: '0' });
  // Only a check that ended before its scan prints no report, and then it says why.
  if (!run.stdout) throw new Error(run.stderr.trimEnd());
  process.stderr.write(run.stderr);
  if (run.code !== 0 && run.code !== 1 && run.code !== incompleteScanCode)
    throw new Error(`The engine returned unexpected exit code ${run.code}.`);
  return run;
}

interface CheckReports {
  code: number;
  coverage: Coverage;
  entries: ReportEntries;
}

function hasCoverage({ report, coverage }: ReportEntry): boolean {
  if (coverage) return coverage.status === 'not-applicable';
  return Boolean(report) && skippedFileCount(report?.skippedFiles) === 0;
}

/** Every checker's report from one `loadwise check --json`. */
async function checkReports(args: readonly string[], directory: string): Promise<CheckReports> {
  const { code, stdout } = await runCheck([...args, '--json'], directory);
  const reports = readCheckReport(stdout);
  const requested =
    LOADWISE_CHECKERS || LOADWISE_SKIP
      ? selectPillars({ only: LOADWISE_CHECKERS || undefined, skip: LOADWISE_SKIP || undefined })
      : [];
  // Archives have no .git marker. Keep annotations and SARIF relative to the checkout.
  const workspace = GITHUB_WORKSPACE && isPathInside(GITHUB_WORKSPACE, directory) ? GITHUB_WORKSPACE : undefined;
  const entries = pillars
    .filter(
      (pillar) =>
        requested.includes(pillar) || Object.hasOwn(reports, pillar.jsonKey) || reports._coverage?.[pillar.jsonKey],
    )
    .map((pillar): ReportEntry => ({
      pillar: pillar.jsonKey,
      root: pillar.findingRoot(directory),
      repositoryDirectory: directory,
      workspace,
      report: reports[pillar.jsonKey],
      coverage: reports._coverage?.[pillar.jsonKey],
    }));
  return {
    code,
    coverage: code !== incompleteScanCode && entries.every(hasCoverage) ? 'complete' : 'incomplete',
    entries,
  };
}

// CheckText prints these lines even when no configuration advice follows. Inapplicable checks have different reasons.
const missingSources =
  /^(?:\w+ skipped|Some JavaScript or TypeScript files were not checked) \(no (?:JavaScript or TypeScript files|tsconfig\.json or jsconfig\.json)\)\.$/m;

/** The readable report, for a run that needs no other output. */
async function printCheck(args: readonly string[], directory: string): Promise<Omit<CheckReports, 'entries'>> {
  const { code, stdout } = await runCheck(args, directory);
  process.stdout.write(actionLogText(stdout));
  const complete = code !== incompleteScanCode && !missingSources.test(stdout);
  return { code, coverage: complete ? 'complete' : 'incomplete' };
}

function omittedFindingsNotice(count: number): string {
  const [subject, verb] = count === 1 ? ['finding', 'is'] : ['findings', 'are'];
  return `${count} existing ${subject} outside the changed lines ${verb} not shown (run loadwise check to see them)`;
}

const existingCountUnavailableNotice =
  'The count of existing findings outside the changed lines is unavailable because the full scan was incomplete.';

function gatingNotice(): string {
  const legacy = LOADWISE_CHANGED_ONLY === 'true';
  const scope = LOADWISE_SCOPE === 'changed' || legacy ? 'changed' : 'auto';
  const instruction = legacy ? 'Remove `changed-only` and set' : 'Set';
  return `Gating on changed lines only (scope: ${scope}). ${instruction} \`scope: all\` to gate on every finding.`;
}

async function announceGating(): Promise<void> {
  const notice = gatingNotice();
  console.log(notice);
  if (GITHUB_STEP_SUMMARY) await fs.promises.appendFile(GITHUB_STEP_SUMMARY, notice + '\n').catch(() => undefined);
}

const uncheckedNotice =
  'Findings outside the changed lines are not checked in this run (run `loadwise check` to see them).';

// The changed-lines scan analyses only the changed files, so the findings it leaves out are counted by a second
// full scan whose report is discarded. That doubles the run time, so only `count-existing` opts into it.
async function noteExistingFindings(directory: string, gatedEntries: ReportEntries): Promise<void> {
  const full = await checkReports(selectionArgs(directory, []), directory);
  // A partial full scan would undercount, so say the count is unavailable rather than print a wrong number.
  const omitted = full.coverage === 'complete' ? omittedFindingCount(gatedEntries, full.entries) : undefined;
  if (omitted === 0) return;
  const notice = omitted === undefined ? existingCountUnavailableNotice : omittedFindingsNotice(omitted);
  console.log(notice);
  if (GITHUB_STEP_SUMMARY) await fs.promises.appendFile(GITHUB_STEP_SUMMARY, notice + '\n').catch(() => undefined);
}

async function writeSarif(entries: ReportEntries): Promise<void> {
  const directory = await fs.promises.mkdtemp(
    path.join(requiredEnvironment(RUNNER_TEMP, 'RUNNER_TEMP'), 'loadwise-report-'),
  );
  const sarifFile = path.join(directory, 'loadwise.sarif');
  if (/[\r\n]/.test(sarifFile)) throw new Error('RUNNER_TEMP must not contain newlines.');
  await fs.promises.writeFile(sarifFile, renderReports('sarif', entries));
  await fs.promises.appendFile(requiredEnvironment(GITHUB_OUTPUT, 'GITHUB_OUTPUT'), `sarif-file=${sarifFile}\n`);
}

function printReports(entries: ReportEntries): void {
  const output = annotate ? renderReports('github', entries) : actionText(entries);
  if (output) console.log(output);
}

// Without the comparison it was asked for, a reliability report is only part of the answer.
function withIncompleteReliability(entries: ReportEntries): ReportEntries {
  return entries.map((entry) =>
    entry.pillar === 'reliability'
      ? { ...entry, coverage: { status: 'incomplete', exitCode: incompleteScanCode } }
      : entry,
  );
}

function explainStrictFailure(entries: ReportEntries | undefined): void {
  const missing = entries?.some(({ report, coverage }) => !report && coverage?.status !== 'not-applicable');
  console.error(
    missing
      ? 'Loadwise: strict-coverage requires a report from every applicable checker.'
      : 'Loadwise: strict-coverage requires every applicable checker to cover all selected files.',
  );
}

async function run(): Promise<{ exitCode: number; coverage: Coverage }> {
  validateBooleanInputs();
  const directory = path.resolve(LOADWISE_PATH || '.');
  const comparison = comparisonArgs(directory, process.env);
  const args = selectionArgs(directory, comparison.flags);
  const strictCoverage = LOADWISE_STRICT_COVERAGE === 'true';
  const countExisting = LOADWISE_COUNT_EXISTING === 'true';
  const needsReports = upload || annotate || GITHUB_STEP_SUMMARY || strictCoverage || countExisting;
  const check: Partial<CheckReports> & Omit<CheckReports, 'entries'> = needsReports
    ? await checkReports(args, directory)
    : await printCheck(args, directory);
  const { entries } = check;
  const coverage = comparison.incomplete ? 'incomplete' : check.coverage;
  // A failed checker can still return a partial report. Its own diagnostic explains the failure.
  const strictFailure =
    strictCoverage && !comparison.incomplete && check.code !== incompleteScanCode && coverage === 'incomplete';
  const exitCode = comparison.incomplete || strictFailure ? incompleteScanCode : check.code;
  if (entries && (annotate || !upload || exitCode === incompleteScanCode)) printReports(entries);
  if (strictFailure) explainStrictFailure(entries);
  if (comparison.flags.length) await announceGating();
  if (comparison.flags.length && entries && exitCode !== incompleteScanCode) {
    if (countExisting) await noteExistingFindings(directory, entries).catch(reportError);
    else console.log(uncheckedNotice);
  }
  if (entries && GITHUB_STEP_SUMMARY)
    await writeSummary(GITHUB_STEP_SUMMARY, comparison.incomplete ? withIncompleteReliability(entries) : entries);
  return { exitCode: await prepareSarifUpload(entries, exitCode), coverage };
}

async function prepareSarifUpload(entries: ReportEntries | undefined, exitCode: number): Promise<number> {
  // Keep missing checkers in annotations and the summary without uploading empty runs to code scanning.
  const reportsForUpload = upload ? entries?.filter(({ report }) => report) : undefined;
  if (reportsForUpload?.length && exitCode !== incompleteScanCode) {
    try {
      await writeSarif(reportsForUpload);
    } catch (error) {
      reportError(error);
      if (!annotate) printReports(reportsForUpload);
      return incompleteScanCode;
    }
  }
  return exitCode;
}

run()
  .catch((error: unknown) => {
    reportError(error);
    return { exitCode: incompleteScanCode, coverage: 'incomplete' };
  })
  // The composite action uploads SARIF before applying the checker exit code.
  .then(({ exitCode, coverage }) =>
    fs.appendFileSync(
      requiredEnvironment(GITHUB_OUTPUT, 'GITHUB_OUTPUT'),
      `exit-code=${exitCode}\ncoverage=${coverage}\n`,
    ),
  )
  .catch((error: unknown) => {
    reportError(error);
    process.exitCode = incompleteScanCode;
  });
