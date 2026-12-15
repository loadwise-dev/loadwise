import path from 'node:path';
import { findingLevel, positivePosition } from './finding-location.js';
import { terminalSafe } from '../system/terminal-safe.js';
import type { ReportEntry } from '../types/report-formats.js';

// The task matcher consumes these exact markers, even when the snapshot has no findings.
const editorScanStart = 'Loadwise scan started';
const editorScanEnd = 'Loadwise scan finished';
const editorScanReady = 'Loadwise watch ready';
// Watch startup uses a non-source resource, so it does not clear diagnostics.
const editorScanBeginPattern = `^(?:${editorScanStart}|${editorScanReady} (.+))$`;
const separator = ' | ';
// Capture the path last so spaces and separators in it cannot shift the diagnostic fields.
const editorProblemPattern = String.raw`^loadwise \| (\d+) \| (\d+) \| (error|warning|info) \| (.+?) \| (.*?) \| ([\s\S]+)$`;

function singleLine(text: string): string {
  return terminalSafe(text).replaceAll(/[\r\n\t\u2028\u2029]/g, ' ');
}

function matcherField(value: string): string {
  // A trailing pipe can form a separator with the next field's leading space.
  return value.replaceAll(/(?<= \|)(?: |$)/g, '\u2009');
}

function formatEditor(entries: readonly ReportEntry[]): string {
  return entries
    .flatMap(({ root, pillar, report }) =>
      (report?.findings ?? []).flatMap((finding) => {
        const message = singleLine(finding.message);
        const ruleId = singleLine(finding.ruleId);
        if (!finding.file) return [`Loadwise (${ruleId}): ${message}`];
        const file = path.resolve(root, finding.file);
        // The built-in matcher trims paths and gives the terminal no way to escape control characters.
        if (singleLine(file) !== file || file !== file.trimEnd() || (path.sep === '/' && file.includes('\\'))) {
          return [
            `Loadwise cannot link ${singleLine(JSON.stringify(file))}:${positivePosition(finding.line)} (${ruleId}): ${message}`,
          ];
        }
        const level = findingLevel(pillar, finding);
        return [
          [
            'loadwise',
            positivePosition(finding.line),
            positivePosition(finding.column),
            level === 'note' ? 'info' : level,
            matcherField(ruleId),
            matcherField(message),
            file,
          ].join(separator),
        ];
      }),
    )
    .join('\n');
}

export { editorProblemPattern, editorScanBeginPattern, editorScanEnd, editorScanReady, editorScanStart, formatEditor };
