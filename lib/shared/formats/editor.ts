import path from 'node:path';
import { findingLevel, positivePosition } from './finding-location.js';
import { terminalSafe } from '../system/terminal-safe.js';
import type { ReportEntry } from '../types/report-formats.js';

// The task matcher consumes these exact markers, even when the snapshot has no findings.
const editorScanStart = 'Loadwise scan started';
const editorScanEnd = 'Loadwise scan finished';
const separator = ' | ';
// A terminal can expand tabs before the problem matcher sees them.
const editorProblemPattern = String.raw`^loadwise \| (.+?) \| (\d+) \| (\d+) \| (error|warning|info) \| (.+?) \| (.*)$`;

function singleLine(text: string): string {
  return terminalSafe(text).replaceAll(/[\r\n\t]/g, ' ');
}

function formatEditor(entries: readonly ReportEntry[]): string {
  return entries
    .flatMap(({ root, pillar, report }) =>
      (report?.findings ?? []).flatMap((finding) => {
        if (!finding.file) return [];
        const file = path.resolve(root, finding.file);
        // Changing a control character in a path would point the editor at a different file.
        if (singleLine(file) !== file || file.includes(separator)) return [];
        const level = findingLevel(pillar, finding);
        return [
          [
            'loadwise',
            file,
            positivePosition(finding.line),
            positivePosition(finding.column),
            level === 'note' ? 'info' : level,
            singleLine(finding.ruleId),
            singleLine(finding.message),
          ].join(separator),
        ];
      }),
    )
    .join('\n');
}

export { editorProblemPattern, editorScanEnd, editorScanStart, formatEditor };
