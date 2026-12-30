import { findingLevel, repositoryFilePath, repositoryPathFor } from './finding-location.js';
import { noSourceConfigReason } from '../reporting/checker-names.js';
import type { Finding } from '../types.js';
import type { FormatPillar, FormatReport, ReportCoverage, ReportEntry } from '../types/report-formats.js';

export interface SkippedFileNote {
  file?: string;
  reason: string;
}

export function skippedFileNotes(skipped: FormatReport['skippedFiles']): readonly SkippedFileNote[] {
  if (typeof skipped !== 'number') return skipped ?? [];
  return skipped > 0 ? [{ reason: `Skipped ${skipped} file${skipped === 1 ? '' : 's'}.` }] : [];
}

export function escapeMarkup(text: string): string {
  return (
    text
      // XML 1.0 excludes these characters from attributes and text.
      // oxlint-disable-next-line eslint/no-control-regex
      .replaceAll(/[\u0000-\u0008\u000B\u000C\u000E-\u001F\uD800-\uDFFF\uFFFE\uFFFF]/gu, '\uFFFD')
      .replaceAll('&', '&amp;')
      .replaceAll('<', '&lt;')
      .replaceAll('>', '&gt;')
      .replaceAll('"', '&quot;')
      .replaceAll("'", '&apos;')
  );
}

export function reportRows({ pillar, root, repositoryDirectory, workspace, report }: ReportEntry) {
  const repositoryPath = repositoryPathFor(root, repositoryDirectory, workspace);
  return (report?.findings ?? []).map((finding: Finding) => ({
    finding,
    file: repositoryFilePath(repositoryPath, finding.file),
    level: findingLevel(pillar, finding),
    pillar,
  }));
}

const incompleteReasonText: Readonly<Record<string, string>> = {
  [noSourceConfigReason]: 'no source configuration (tsconfig.json or jsconfig.json) was found',
};

export function incompleteReason(
  coverage: Extract<ReportCoverage, { status: 'incomplete' }>,
  report: ReportEntry['report'],
): string {
  if (coverage.exitCode !== undefined) return `Incomplete checker run (exit ${coverage.exitCode}).`;
  const description = incompleteReasonText[coverage.reason] ?? coverage.reason;
  return report
    ? `Some JavaScript or TypeScript files were not checked: ${description}.`
    : `Checker report unavailable: ${description}.`;
}

interface CoverageNote {
  pillar: FormatPillar;
  reason: string;
  file?: string;
  /** The pillar does not apply to the project: an explanation, not missing coverage. */
  notApplicable?: true;
}

export function coverageNotes({
  pillar,
  root,
  repositoryDirectory,
  workspace,
  report,
  coverage,
}: ReportEntry): CoverageNote[] {
  const notes: CoverageNote[] = [];
  if (coverage?.status === 'not-applicable') {
    notes.push({ pillar, reason: `Not applicable. ${coverage.reason}`, notApplicable: true });
  } else if (coverage?.status === 'incomplete') {
    notes.push({ pillar, reason: incompleteReason(coverage, report) });
  } else if (!report) {
    notes.push({ pillar, reason: 'Checker report unavailable.' });
  }
  const skipped = skippedFileNotes(report?.skippedFiles);
  if (!skipped.length) return notes;
  const repositoryPath = repositoryPathFor(root, repositoryDirectory, workspace);
  for (const { file, reason } of skipped) {
    const location = repositoryFilePath(repositoryPath, file);
    notes.push({ pillar, reason, ...(location && { file: location }) });
  }
  return notes;
}
