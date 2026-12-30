import { skippedFileCount } from './exit-code-with-skips.js';
import { printFindings } from './finding-text.js';
import { terminalPrinter } from '../system/terminal-safe.js';
import { impactRankOf } from '../formats/finding-impact.js';
import { markdownCell } from '../formats/readable.js';
import { reportRows } from '../formats/report-rows.js';
import type { ReportEntry } from '../types/report-formats.js';

// GitHub rejects a job summary over 1 MiB. Each cell is cut and each row escapes to at most six characters
// per character, so this stays far below that limit.
const maxFindingRows = 100;
const maxCellCharacters = 200;
const unknownImpact = '—';

function truncated(text: string): string {
  const characters = [...text];
  return characters.length > maxCellCharacters ? `${characters.slice(0, maxCellCharacters - 1).join('')}…` : text;
}

function summaryCell(text: string): string {
  return markdownCell(truncated(text));
}

function findingsTable(entries: readonly ReportEntry[]): string[] {
  const findings = entries
    .flatMap((entry) => reportRows(entry).map((row) => ({ ...row, rank: impactRankOf(row.finding) })))
    .sort((left, right) => right.rank - left.rank);
  if (findings.length === 0) return [];
  const rows = findings.slice(0, maxFindingRows).map(({ finding, file }) => {
    const location = file ? [file, finding.line].filter((part) => part !== undefined).join(':') : 'Project';
    const impact = finding.impactLevel ?? unknownImpact;
    return `| ${summaryCell(finding.ruleId)} | ${summaryCell(location)} | ${impact} |`;
  });
  const hidden = findings.length - rows.length;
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
