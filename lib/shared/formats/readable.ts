import type { ReportEntry } from '../types/report-formats.js';
import { coverageNotes, escapeMarkup, reportRows } from './report-rows.js';

function reportSummary(entries: readonly ReportEntry[]) {
  const rows = entries.flatMap(reportRows).map(({ pillar, file, level, finding }) => ({
    cells: [
      pillar,
      file ? [file, finding.line, finding.column].filter((part) => part !== undefined).join(':') : 'Project',
      finding.ruleId,
      level,
      finding.message,
    ],
  }));
  const coverage = entries
    .flatMap(coverageNotes)
    .map(({ pillar, file, reason }) => [pillar, file, reason].filter(Boolean).join(' — '));
  const scanned = entries.filter(({ report }) => Boolean(report)).length;
  const summary = `${rows.length} finding${rows.length === 1 ? '' : 's'} across ${scanned} of ${entries.length} selected checkers.`;
  return { rows, coverage, summary };
}

// "@" and a "#" before digits are written as entities: they read the same, but a pull-request comment
// no longer mentions people or links issues from text that came from the scanned code.
export function markdownCell(text: string): string {
  return escapeMarkup(text.replaceAll(/[\r\n]+/g, ' ')).replaceAll(
    /[\x60|[\]_*\\@]|#(?=\d)/g,
    (value) => `&#${value.charCodeAt(0)};`,
  );
}

const headings = ['Checker', 'Location', 'Rule', 'Level', 'Finding'];

export function formatMarkdown(entries: readonly ReportEntry[]): string {
  const { rows, coverage, summary } = reportSummary(entries);
  const findings = rows.length
    ? [
        '| ' + headings.join(' | ') + ' |',
        '| --- | --- | --- | --- | --- |',
        ...rows.map(({ cells }) => '| ' + cells.map(markdownCell).join(' | ') + ' |'),
      ]
    : [];
  const notes = coverage.length ? ['## Coverage', '', ...coverage.map((note) => '- ' + markdownCell(note)), ''] : [];
  return ['# Loadwise report', '', summary, '', ...notes, ...findings].join('\n').trimEnd();
}

export function formatHtml(entries: readonly ReportEntry[]): string {
  const { rows, coverage, summary } = reportSummary(entries);
  const table = rows.length
    ? [
        '<h2>Findings</h2>',
        '<table><thead><tr>' + headings.map((heading) => `<th scope="col">${heading}</th>`).join('') + '</tr></thead>',
        '<tbody>',
        ...rows.map(
          ({ cells }) => '<tr>' + cells.map((part) => '<td>' + escapeMarkup(part) + '</td>').join('') + '</tr>',
        ),
        '</tbody></table>',
      ]
    : [];
  const notes = coverage.length
    ? ['<h2>Coverage</h2>', '<ul>', ...coverage.map((note) => '<li>' + escapeMarkup(note) + '</li>'), '</ul>']
    : [];
  return [
    '<!doctype html>',
    '<html lang="en"><head><meta charset="utf-8">',
    '<meta name="viewport" content="width=device-width, initial-scale=1">',
    '<meta http-equiv="Content-Security-Policy" content="default-src \'none\'; style-src \'unsafe-inline\'">',
    '<title>Loadwise report</title>',
    '<style>body{font:1rem/1.5 system-ui,sans-serif;margin:2rem;overflow-wrap:anywhere}table{border-collapse:collapse;width:100%}th,td{padding:.55rem;border-bottom:1px solid #888;text-align:left;vertical-align:top}td{white-space:pre-wrap}</style>',
    '</head><body><main>',
    '<h1>Loadwise report</h1>',
    '<p>' + summary + '</p>',
    ...notes,
    ...table,
    '</main></body></html>',
  ].join('\n');
}
