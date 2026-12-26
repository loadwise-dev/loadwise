// What a caller of a scan reads from each checker's run, whether the Go engine or the Node CLI made the runs.
import { explainFinding } from './confidence.js';
import { hasRequiredFindingFields } from './scan-response.js';
import { configlessCoverage, projectConfig, uncheckedWorkspaces } from '../workspaces.js';
import type { parseCheckArgs } from '../check-args.js';
import type { ChildRun, CheckerReport } from '../types/checker-run.js';

const thresholdMetCode = 1;
const invalidInputCode = 2;

type CheckRun = ChildRun | undefined;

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

// Why a successful scan still left sources unread: a workspace package or nested project without a config it can use.
// Callers that judge absence (pruning a baseline, unused dismissals) refuse such a scan, as fixes do.
function sourceCoverageGap({
  selected,
  directory,
}: Pick<ReturnType<typeof parseCheckArgs>, 'selected' | 'directory'>): string | undefined {
  if (!selected.some(({ name }) => name !== 'maint') || projectConfig(directory)) return;
  const unchecked = uncheckedWorkspaces(directory);
  if (unchecked.length)
    return 'workspace packages are missing a source config: ' + unchecked.map(({ name }) => name).join(', ');
  if (configlessCoverage(directory)?.skippedSources?.length)
    return `no tsconfig.json or jsconfig.json in ${directory} covers the sources under nested project configs`;
}

// A second scan that also returns the findings hidden as contextual and ignores the baseline, because a comment
// dismisses a finding in either state. A checker with no report is left out, so its rules are not judged.
// A checker that exited 2 can still print a partial report, and a file it did not analyse would look like it had
// no findings. Callers that delete or judge things from absence refuse such a scan, like scanForFixes does.
function requireCompleteRun(run: CheckRun, title: string, action: string): void {
  if (run && !run.notApplicable && ![0, thresholdMetCode].includes(run.code))
    throw new Error(`The ${title} scan did not complete (exit code ${run.code}). ${action}`);
}

export { parsedReport, requireCompleteRun, sourceCoverageGap };
