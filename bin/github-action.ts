import fs from 'node:fs';
import path from 'node:path';
import { runCheck } from '../lib/shared/check.js';
import { comparisonArgs } from '../lib/shared/reporting/action-comparison.js';
import { renderReports } from '../lib/shared/formats/index.js';
import { actionSummary, actionText } from '../lib/shared/reporting/action-summary.js';
import { optionArguments } from '../lib/shared/system/shell-argument.js';
import type { ReportEntry } from '../lib/shared/types/report-formats.js';

const {
  GITHUB_OUTPUT,
  GITHUB_STEP_SUMMARY,
  RUNNER_TEMP,
  LOADWISE_CHECKERS,
  LOADWISE_PATH,
  LOADWISE_CHANGED_ONLY,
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

function validateBooleanInputs(): void {
  const inputs = {
    'strict-coverage': LOADWISE_STRICT_COVERAGE,
    'changed-only': LOADWISE_CHANGED_ONLY,
    'upload-sarif': LOADWISE_UPLOAD_SARIF,
    annotations: LOADWISE_ANNOTATIONS,
    'include-contextual': LOADWISE_INCLUDE_CONTEXTUAL,
    online: LOADWISE_ONLINE,
  };
  for (const [name, value] of Object.entries(inputs)) {
    if (value !== undefined && value !== 'true' && value !== 'false') throw new Error(`${name} must be true or false.`);
  }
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

async function writeSarif(entries: ReportEntries): Promise<void> {
  const directory = await fs.promises.mkdtemp(
    path.join(requiredEnvironment(RUNNER_TEMP, 'RUNNER_TEMP'), 'loadwise-report-'),
  );
  const sarifFile = path.join(directory, 'loadwise.sarif');
  if (/[\r\n]/.test(sarifFile)) throw new Error('RUNNER_TEMP must not contain newlines.');
  await fs.promises.writeFile(sarifFile, renderReports('sarif', entries));
  await fs.promises.appendFile(requiredEnvironment(GITHUB_OUTPUT, 'GITHUB_OUTPUT'), `sarif-file=${sarifFile}\n`);
}

async function run(): Promise<{ exitCode: number; coverage: Coverage }> {
  validateBooleanInputs();
  const args: string[] = [];
  const directory = path.resolve(LOADWISE_PATH || '.');
  if (LOADWISE_CHECKERS) args.push(...optionArguments('--only', LOADWISE_CHECKERS));
  const comparison = comparisonArgs(directory, process.env);
  args.push(...comparison.flags);
  if (LOADWISE_FAIL_ON) args.push(...optionArguments('--fail-on', LOADWISE_FAIL_ON));
  args.push(...policyArgs(directory));
  const strictCoverage = LOADWISE_STRICT_COVERAGE === 'true';
  if (upload || annotate || GITHUB_STEP_SUMMARY || strictCoverage) args.push('--format', upload ? 'sarif' : 'github');
  args.push('--', directory);

  let missingReport = false;
  let reportsForUpload: ReportEntries | undefined;
  let reportsForSummary: ReportEntries | undefined;
  function actionFormats(_format: string, entries: ReportEntries): string {
    missingReport = entries.some(({ report, coverage }) => !report && coverage?.status !== 'not-applicable');
    // Keep missing checkers in annotations and the summary without uploading empty runs to code scanning.
    if (upload) reportsForUpload = entries.filter(({ report }) => report);
    if (GITHUB_STEP_SUMMARY) {
      reportsForSummary = entries.map((entry) =>
        comparison.incomplete && entry.pillar === 'reliability'
          ? { ...entry, coverage: { status: 'incomplete', exitCode: incompleteScanCode } }
          : entry,
      );
    }
    if (annotate) return renderReports('github', entries);
    return upload ? '' : actionText(entries);
  }

  let coverage: Coverage = 'incomplete';
  const sourceExitCode = await runCheck(args, undefined, actionFormats, (state) => {
    if (!comparison.incomplete) coverage = state;
  });
  // A failed checker can still return a partial report. Its own diagnostic explains the failure.
  const strictFailure = strictCoverage && !comparison.incomplete && missingReport;
  const exitCode = comparison.incomplete || strictFailure ? incompleteScanCode : sourceExitCode;
  if (strictFailure) console.error('Loadwise: strict-coverage requires a report from every applicable checker.');
  if (reportsForSummary && GITHUB_STEP_SUMMARY) await writeSummary(GITHUB_STEP_SUMMARY, reportsForSummary);
  if (reportsForUpload?.length && exitCode !== incompleteScanCode) {
    try {
      await writeSarif(reportsForUpload);
    } catch (error) {
      reportError(error);
      return { exitCode: incompleteScanCode, coverage };
    }
  }
  return { exitCode, coverage };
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
