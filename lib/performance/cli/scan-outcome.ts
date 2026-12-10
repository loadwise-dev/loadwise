import type { Finding, ScanResult } from '../../shared/types.js';
import type { ChangedScope, SourceScanValues } from '../types/source-scan-values.js';
import { fixAllCommand } from '../../shared/fix/fix-command.js';
import type { SourceCommand } from '../types/source-command.js';
import type { PillarOutput } from './cli-types.js';
import { errorMessage } from '../../shared/system/error-code.js';
import { terminalSafe } from '../../shared/system/terminal-safe.js';
import { isExpectedCliError } from '../../shared/system/sentry.js';

interface SourceResultInput {
  result: ScanResult;
  values: SourceScanValues;
  project: string | undefined;
  baselineOptions: SourceScanValues['baselineOptions'];
  positionals: readonly string[];
  scope: ChangedScope | undefined;
  /** The checker whose fix command the report prints. */
  command: SourceCommand;
  // A caller of checkCode may ask for the findings instead of an exit code.
  report: (result: ScanResult, values: SourceScanValues) => number | Finding[] | Promise<number | Finding[]>;
}

function noteEmptyIgnoredScan(result: ScanResult, values: SourceScanValues, scope: ChangedScope | undefined): void {
  // TypeScript rejects a project with no inputs, but one emptied by ignore globs scans nothing
  // without complaint.
  if (scope || !values.settings.isIgnored || result.scannedFiles !== 0) return;
  console.error(
    `Note: every source file matches "ignore" in ${values.settings.filename}; no files were left to check.`,
  );
}

const invalidInputExitCode = 2;

function exitCodeWithSkips(result: Pick<ScanResult, 'skippedFiles'>, code: number): number {
  return result.skippedFiles?.length ? invalidInputExitCode : code;
}

function reportSourceResult({
  result,
  values,
  project,
  baselineOptions,
  positionals,
  scope,
  report,
  command,
}: SourceResultInput): number | Finding[] | Promise<number | Finding[]> {
  const reportValues = {
    ...values,
    project,
    baselineOptions,
    fixCommand: fixAllCommand(command, project, positionals, values),
  };
  return report(result, scope ? { ...reportValues, changedLines: scope.changedLines } : reportValues);
}

// The shared `check` pass prints one report per checker. A checker that fails while reporting reports an incomplete
// scan on its own, so the reports of the checkers that finished are kept. Every failure names its checker. An
// unexpected error is also collected in `unexpected` for the caller to rethrow once every report is printed, so it
// still reaches the CLI's crash reporting.
async function isolatedPillarOutput(
  checker: string,
  produce: () => Promise<PillarOutput>,
  unexpected: unknown[],
): Promise<PillarOutput> {
  try {
    return await produce();
  } catch (error) {
    console.error(terminalSafe(`The ${checker} checker failed: ${errorMessage(error)}`));
    if (!isExpectedCliError(error)) unexpected.push(error);
    return { code: invalidInputExitCode, stdout: '' };
  }
}

async function editorAnalyzers() {
  const [{ reliabilityAnalyzers, accessibilityAnalyzer }, { analyzer }] = await Promise.all([
    import('../projects.js'),
    import('../../security/cli.js'),
  ]);
  return [...reliabilityAnalyzers, analyzer, accessibilityAnalyzer];
}

export { editorAnalyzers, exitCodeWithSkips, isolatedPillarOutput, noteEmptyIgnoredScan, reportSourceResult };
