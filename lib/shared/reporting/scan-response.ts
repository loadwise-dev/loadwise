import { isRecord } from '../system/is-record.js';
import { pillarOrder, reportNames } from './checker-names.js';
import type { ScanChecker, ScanReport, ScanResult } from '../../../types/scan.js';

export function hasRequiredFindingFields(value: unknown): boolean {
  return isRecord(value) && typeof value.ruleId === 'string' && typeof value.message === 'string';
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
  const missing = Object.entries(reportNames).some(([name, key]) => {
    const coverage = report._coverage?.[key];
    if (coverage?.status === 'incomplete') return true;
    if (report[key]) return false;
    if (report[key] === undefined && !requested.has(key) && !requested.has(name)) return false;
    return (
      key !== 'accessibility' || coverage?.status !== 'not-applicable' || coverage.reason !== 'no-frontend-sources'
    );
  });
  return exitCode === 2 || missing
    ? { status: 'incomplete', exitCode, report, notes }
    : { status: 'complete', exitCode, report, notes };
}
