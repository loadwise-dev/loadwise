import type { Finding } from '../types.js';
import type { FixableFinding } from '../types/fix-run.js';
import { printTerminalLine } from '../system/terminal-safe.js';
import { writeFixes } from './fix-convergence.js';
import { diffLines, openChoicePrompt } from './fix-terminal.js';
import type { FixScopeGuard } from './fix-scope.js';

const INCOMPATIBLE_FLAGS = [
  'apply',
  'yes',
  'all',
  'id',
  'dry-run',
  'handoff',
  'json',
  'patch',
  'reverse',
  'record-reversal',
  'polyglot-preview',
] as const;

export function validateInteractive(values: Readonly<Record<string, unknown>>): void {
  const conflict = INCOMPATIBLE_FLAGS.find((flag) => values[flag] !== undefined);
  if (conflict) throw new Error(`--interactive cannot be combined with --${conflict}.`);
  if (!process.stdin.isTTY) throw new Error('--interactive must be run in a terminal.');
}

interface InteractiveInput {
  automatic: FixableFinding[];
  manual: Finding[];
  review: FixableFinding[];
  outsideScope: { finding: Finding; reason: string }[];
}

interface InteractiveOptions {
  format?: boolean;
  verifyTypes?: boolean;
  guard?: FixScopeGuard;
}

async function askForApprovals(
  { automatic, review }: Pick<InteractiveInput, 'automatic' | 'review'>,
  showFinding: (finding: FixableFinding) => void,
): Promise<FixableFinding[]> {
  const approved: FixableFinding[] = [];
  if (!automatic.length && !review.length) return approved;
  const reviewed = new Set(review);
  const prompt = openChoicePrompt();
  let approveAutomatic = false;
  try {
    for (const finding of [...automatic, ...review]) {
      const needsReview = reviewed.has(finding);
      if (approveAutomatic && !needsReview) {
        approved.push(finding);
        continue;
      }
      showFinding(finding);
      for (const change of finding.fix.changes) {
        printTerminalLine(`    ${change.file}:${change.line}`);
        for (const line of diffLines(change.before, change.after)) printTerminalLine(line);
      }
      const answer = await prompt.ask(
        needsReview ? 'Apply this review-marked fix? [y/N/q] ' : 'Apply this fix? [y/N/a/q] ',
        !needsReview,
      );
      if (prompt.interrupted) return [];
      if (answer === 'q') break;
      if (answer === 'a') approveAutomatic = true;
      if (answer === 'a' || answer === 'y') approved.push(finding);
    }
  } finally {
    prompt.close();
  }
  return approved;
}

export async function applyInteractiveFixes(
  classified: InteractiveInput,
  directory: string,
  options: InteractiveOptions,
  showFinding: (finding: FixableFinding) => void,
) {
  const { automatic, manual, review, outsideScope } = classified;
  const approved = await askForApprovals(classified, showFinding);
  if (approved.some(({ ruleId }) => ruleId === 'unused-export' || ruleId === 'unused-import')) {
    const { combineApprovedBindings } = await import('../../maintainability/unused/module-usage-named-exports.js');
    await combineApprovedBindings(approved);
  }
  const written = writeFixes(approved, directory, {
    format: options.format ?? false,
    verifyTypes: options.verifyTypes ?? true,
    validateUpdates: options.guard?.validateUpdates,
  });
  const approvedSet = new Set(approved);
  return {
    automatic,
    manual,
    review,
    pendingReview: review.filter((finding) => !approvedSet.has(finding)),
    ...written,
    refused: [...outsideScope, ...written.refused],
    reversalId: undefined,
  };
}
