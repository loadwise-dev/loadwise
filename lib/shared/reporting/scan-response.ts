import { isRecord } from '../system/is-record.js';
import { pillarOrder, reportNames } from './checker-names.js';
import type { PillarName } from '../types/pillar-name.js';
import type { ScanChecker, ScanReport, ScanResult } from '../../../types/scan.js';

export function hasRequiredFindingFields(value: unknown): boolean {
  return isRecord(value) && typeof value.ruleId === 'string' && typeof value.message === 'string';
}

const noReportReason = 'no-report';
const firstFailureExitCode = 2;

export function isNotApplicable(name: string, result: unknown, detail: unknown): boolean {
  if (result !== null && result !== undefined) return false;
  if (!isRecord(detail) || detail.status !== 'not-applicable' || 'exitCode' in detail) return false;
  return (
    (name === 'accessibility' && detail.reason === 'no-frontend-sources') ||
    (name === 'maintainability' && detail.reason === 'no-supported-sources')
  );
}

function coverageReason(coverage: unknown, fallback: string): string {
  return isRecord(coverage) && typeof coverage.reason === 'string' ? coverage.reason : fallback;
}

/** The reason a checker did not complete, or undefined when its section is complete or legitimately empty. */
function incompleteReason(report: ScanReport, key: PillarName, wasRequested: boolean): string | undefined {
  const coverage = report._coverage?.[key];
  if (coverage?.status === 'incomplete') {
    if ('exitCode' in coverage && Number.isInteger(coverage.exitCode) && coverage.exitCode >= firstFailureExitCode)
      return `exit-code-${String(coverage.exitCode)}`;
    return coverageReason(coverage, noReportReason);
  }
  if (report[key]) return undefined;
  if (report[key] === undefined && !wasRequested) return undefined;
  const exempt =
    coverage?.status === 'not-applicable' &&
    ((key === 'accessibility' && coverage.reason === 'no-frontend-sources') ||
      (key === 'maintainability' && coverage.reason === 'no-supported-sources'));
  return exempt ? undefined : coverageReason(coverage, noReportReason);
}

/** The CLI owns config-based selection. Explicit selections must also be present in the response. */
export function scanResponse(
  code: number,
  stdout: string,
  notes: string,
  checkers?: readonly ScanChecker[],
): ScanResult {
  let report: ScanReport;
  try {
    const parsed: unknown = JSON.parse(stdout);
    if (!isRecord(parsed) || !pillarOrder.some((key) => Object.hasOwn(parsed, key)))
      throw new Error('Missing checker results.');
    for (const key of pillarOrder) {
      const section = parsed[key];
      if (section === undefined || section === null) continue;
      if (!isRecord(section) || !Array.isArray(section.findings) || !section.findings.every(hasRequiredFindingFields))
        throw new Error('Malformed checker result.');
    }
    report = parsed;
  } catch {
    return {
      status: 'incomplete',
      exitCode: 2,
      report: null,
      notes: [notes, 'The checker returned unreadable JSON.'].filter(Boolean).join('\n'),
    };
  }
  const exitCode = code === 0 || code === 1 ? code : 2;
  const requested = new Set(checkers?.flatMap((checker) => checker.split(',').map((name) => name.trim())));
  const incompleteCheckers = Object.entries(reportNames).flatMap(([name, key]) => {
    const reason = incompleteReason(report, key, requested.has(key) || requested.has(name));
    return reason === undefined ? [] : [{ checker: key, reason }];
  });
  const missing = incompleteCheckers.length > 0;
  return exitCode === 2 || missing
    ? { status: 'incomplete', exitCode, report, notes, incompleteCheckers }
    : { status: 'complete', exitCode, report, notes, incompleteCheckers };
}

export function reportedSkipCount(skipped: unknown): number | undefined {
  if (skipped === undefined) return 0;
  if (Array.isArray(skipped)) return skipped.length;
  if (typeof skipped === 'number' && Number.isSafeInteger(skipped) && skipped >= 0) return skipped;
}
