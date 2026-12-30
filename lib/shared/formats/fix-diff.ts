import type { FindingFix } from '../types.js';

/** Plain text shared by the terminal detail pane and the HTML report. */
export function formatFixDiff(fix: FindingFix | undefined): string {
  if (!fix) return '';
  const lines: string[] = [];
  for (const [index, change] of (fix.changes ?? []).entries()) {
    if (index > 0) lines.push('');
    const position = change.line !== undefined ? `:${change.line}` : '';
    if (change.file) lines.push(`--- ${change.file}${position}`);
    if (change.before) {
      for (const line of change.before.split(/\r?\n/)) lines.push(`- ${line}`);
    }
    if (change.after) {
      for (const line of change.after.split(/\r?\n/)) lines.push(`+ ${line}`);
    }
  }
  if (fix.note) {
    if (lines.length) lines.push('');
    lines.push(fix.note);
  }
  return lines.join('\n');
}
