// The terminal report of a fix run: what was applied or previewed, what still needs review or a manual change,
// and what was refused.
import { stylePatchLine } from '../system/terminal-style.js';
import { printTerminalLine, terminalSafe } from '../system/terminal-safe.js';
import { relativePosix } from '../system/posix-path.js';
import { ruleWhy } from './fix-presentation.js';
import { labelledLines, previewDiff } from './fix-terminal.js';
import { groupByReason } from '../reporting/reason-groups.js';
import { printRunNotes } from './fix-run-notes.js';
import type { Finding } from '../types.js';
import type { FileUpdate, FixableFinding } from '../types/fix-run.js';

interface FixReportResult {
  applied: readonly FixableFinding[];
  manual: readonly Finding[];
  review: readonly Finding[];
  pendingReview: readonly FixableFinding[];
  refused: readonly { finding: Finding; reason: string }[];
  changedFiles: number;
  updates: readonly FileUpdate[];
  reversalId?: string;
}

function location(finding: Finding): string {
  return `${finding.file}:${finding.line}  ${finding.checker}/${finding.ruleId}  #${finding.id}`;
}

function counted(count: number, noun: string, plural = noun + 's'): string {
  return `${count} ${count === 1 ? noun : plural}`;
}

function printExplanation(label: string, text: string | undefined, indent: string): void {
  if (!text) return;
  for (const line of labelledLines(label, text, indent)) printTerminalLine(line);
}

// Why a lower-confidence finding is one, as `check --all-findings` says it.
function printContext(finding: Finding, markContext: boolean | undefined, indent: string): void {
  if (markContext) printExplanation('Lower confidence', finding.contextualReason, indent);
}

function printFixes(applied: readonly FixableFinding[], markContext?: boolean): void {
  for (const group of groupByReason(applied, (finding) => [finding.checker, finding.ruleId])) {
    const [first] = group;
    const multiple = group.length > 1;
    const title = multiple
      ? `${first.checker}/${first.ruleId}  (${counted(group.length, 'fix', 'fixes')})`
      : location(first);
    printTerminalLine('  ' + title);
    printExplanation('Why', ruleWhy(first.ruleId), '    ');
    for (const finding of group) {
      if (multiple) printTerminalLine(`    ${finding.file}:${finding.line}  #${finding.id}`);
      printExplanation('Note', finding.fix.note, multiple ? '      ' : '    ');
      printContext(finding, markContext, multiple ? '      ' : '    ');
    }
  }
}

function printOutstanding(title: string, findings: readonly Finding[], markContext: boolean | undefined): void {
  if (!findings.length) return;
  console.log(`\n${title} (${findings.length})`);
  for (const finding of findings) {
    printTerminalLine('  ' + location(finding));
    printContext(finding, markContext, '    ');
  }
}

function printDryRunDiff(updates: readonly FileUpdate[], directory: string): void {
  const printPatch = (line: string) => console.log(stylePatchLine(terminalSafe(line)));
  for (const { file, before, after } of updates) {
    const rel = relativePosix(directory, file);
    printPatch(before === undefined ? '--- /dev/null' : `--- a/${rel}`);
    printPatch(`+++ b/${rel}`);
    for (const line of previewDiff(before ?? '', after)) printPatch(line);
  }
}

function printFixReport(
  result: FixReportResult,
  directory: string,
  instructions: string,
  { includeReview, dryRun, markContext }: { includeReview: boolean; dryRun: boolean; markContext?: boolean },
  runNotes: { format: boolean; staged: boolean | undefined },
): void {
  const { applied, manual, review, refused, changedFiles, updates } = result;
  const editKind = dryRun ? 'proposed' : includeReview ? 'generated' : 'automatic';
  const summary = `${counted(applied.length, editKind + ' fix', editKind + ' fixes')} in ${counted(changedFiles, 'file')}`;
  console.log(`${dryRun ? 'Preview' : 'Applied'}: ${summary}.`);
  printFixes(applied, markContext);
  if (includeReview && review.length) {
    const reviewedIds = new Set(review.map((finding) => finding.id));
    const reviewCount = applied.filter((finding) => reviewedIds.has(finding.id)).length;
    if (reviewCount) console.log(`  Includes ${counted(reviewCount, 'review-marked fix', 'review-marked fixes')}.`);
  }
  if (dryRun && updates.length) {
    console.log('\nDiff');
    printDryRunDiff(updates, directory);
  }
  printOutstanding('Requires individual review', result.pendingReview, markContext);
  const unsafeFixCount = includeReview
    ? 0
    : result.pendingReview.filter(({ fix }) => !fix.requiresExplicitSelection).length;
  if (unsafeFixCount)
    console.log(`
${counted(unsafeFixCount, 'more fix', 'more fixes')} available with --unsafe-fixes (review each change first).`);
  printOutstanding('Manual changes', manual, markContext);
  if (refused.length) {
    console.log(`\nRefused fixes (${refused.length})`);
    for (const { finding, reason } of refused) {
      printTerminalLine('  ' + location(finding));
      printContext(finding, markContext, '    ');
      for (const line of labelledLines('Reason', reason, '    ')) printTerminalLine(line);
    }
  }
  if (!dryRun || changedFiles) console.log('\n' + terminalSafe(instructions));
  printRunNotes({ dryRun, changedFiles, reversalId: result.reversalId, ...runNotes });
}

export { location, printFixes, printFixReport };
