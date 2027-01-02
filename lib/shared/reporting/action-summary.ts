import { printFindings } from './finding-text.js';
import { skippedFileCount } from './exit-code-with-skips.js';
import { terminalPrinter } from '../system/terminal-safe.js';
import { impactRankOf, limitPerImpact } from '../formats/finding-impact.js';
import { markdownCell } from '../formats/readable.js';
import { repositoryFilePath, repositoryPathFor } from '../formats/finding-location.js';
import type { ReportEntry, RepositoryPath } from '../types/report-formats.js';
import type { Finding } from '../types.js';

// GitHub rejects a job summary over 1 MiB. Each cell is cut and each row escapes to at most six characters
// per character, so this stays far below that limit.
const maxFindingRows = 100;
const maxCellCharacters = 200;
const unknownImpact = '—';

function summaryCell(text: string, keep: 'start' | 'end' = 'start'): string {
  const characters = [...text];
  if (characters.length <= maxCellCharacters) return markdownCell(text);
  const retained = maxCellCharacters - 1;
  return markdownCell(
    keep === 'end' ? `…${characters.slice(-retained).join('')}` : `${characters.slice(0, retained).join('')}…`,
  );
}

function findingsTable(entries: readonly ReportEntry[]): string[] {
  const retain = limitPerImpact(maxFindingRows);
  const findings: { finding: Finding; repositoryPath: RepositoryPath; rank: number }[] = [];
  let total = 0;
  for (const { root, repositoryDirectory, workspace, report } of entries) {
    if (!report?.findings.length) continue;
    total += report.findings.length;
    const repositoryPath = repositoryPathFor(root, repositoryDirectory, workspace);
    for (const finding of report.findings) {
      const rank = impactRankOf(finding);
      if (retain(rank)) findings.push({ finding, repositoryPath, rank });
    }
  }
  if (findings.length === 0) return [];
  findings.sort((left, right) => right.rank - left.rank);
  const rows = findings.slice(0, maxFindingRows).map(({ finding, repositoryPath }) => {
    const file = repositoryFilePath(repositoryPath, finding.file);
    const column = finding.line === undefined ? undefined : finding.column;
    const location = file ? [file, finding.line, column].filter((part) => part !== undefined).join(':') : 'Project';
    const impact = finding.impactLevel ?? unknownImpact;
    return `| ${summaryCell(finding.ruleId)} | ${summaryCell(location, 'end')} | ${impact} |`;
  });
  const hidden = total - rows.length;
  return [
    '### Findings',
    '',
    '| Rule | Location | Impact |',
    '| --- | --- | --- |',
    ...rows,
    ...(hidden > 0 ? ['', `${hidden} more finding${hidden === 1 ? '' : 's'} not listed.`] : []),
    '',
  ];
}

function actionSummary(entries: readonly ReportEntry[]): string {
  const rows = entries.map(({ pillar, report, coverage }) => {
    const skipped = skippedFileCount(report?.skippedFiles);
    const state = coverage?.status ?? (!report ? 'unavailable' : skipped > 0 ? 'incomplete' : 'complete');
    const findings = report?.findings.length ?? '—';
    return `| ${pillar} | ${findings} | ${report ? skipped : '—'} | ${state} |`;
  });
  return [
    '## Loadwise check',
    '',
    '| Checker | Findings | Skipped files | Coverage |',
    '| --- | ---: | ---: | --- |',
    ...rows,
    '',
    ...findingsTable(entries),
  ].join('\n');
}

// The runner interprets workflow delimiters even inside ordinary report text.
function actionLogText(text: string): string {
  if (process.env.GITHUB_ACTIONS !== 'true') return text;
  return text.replaceAll(/^[^\S\r\n\u2028\u2029]*::/gm, '\uFFFD$&').replaceAll('##[', '##\uFFFD[');
}

function actionText(entries: readonly ReportEntry[]): string {
  const lines: string[] = [];
  const print = terminalPrinter((line) => lines.push(line));
  for (const { pillar, report } of entries) {
    if (!report) continue;
    lines.push(`== ${pillar[0].toUpperCase()}${pillar.slice(1)} ==`);
    printFindings(report.findings, undefined, print);
    lines.push(`${report.findings.length} finding(s)`, '');
  }
  return actionLogText(lines.join('\n'));
}

export { actionLogText, actionSummary, actionText };
