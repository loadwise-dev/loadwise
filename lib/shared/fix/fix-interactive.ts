import type { Finding, FixChange } from '../types.js';
import type { FixableFinding } from '../types/fix-run.js';
import { syntaxBatch } from '../system/syntax-engine.js';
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

type BindingRule = 'unused-import' | 'unused-export';

// The rule whose approved removals from one import or export list are combined: an import removal, or an export
// removal that had to be selected by itself.
function bindingRule({ ruleId, fix }: FixableFinding): BindingRule | undefined {
  if (ruleId === 'unused-import') return ruleId;
  return ruleId === 'unused-export' && fix.requiresExplicitSelection ? ruleId : undefined;
}

// Each approved removal was previewed alone, so two from the same list would overlap. Approvals arrive after the
// scan: the edits that share a line are matched to its list entries and replaced by one edit that removes them all.
function combineApprovedBindings(approved: readonly FixableFinding[]): void {
  const groups = new Map<string, { ruleId: BindingRule; changes: FixChange[] }>();
  for (const finding of approved) {
    const ruleId = bindingRule(finding);
    if (!ruleId || finding.fix.changes.length !== 1) continue;
    const [change] = finding.fix.changes;
    const key = JSON.stringify([ruleId, change.file, change.line, change.before]);
    const group = groups.get(key) ?? { ruleId, changes: [] };
    group.changes.push(change);
    groups.set(key, group);
  }
  const shared = [...groups.values()].filter(({ changes }) => changes.length > 1);
  const combined = syntaxBatch(
    'combineBindings',
    shared.map(({ ruleId, changes }) => ({
      ruleId,
      before: changes[0].before,
      afters: changes.map(({ after }) => after),
    })),
  );
  for (const [index, { changes }] of shared.entries()) {
    const answer = combined[index];
    if (answer instanceof Error) throw answer;
    // A list the engine cannot match entry by entry keeps its separate edits, which the overlap check then refuses.
    if (answer.after === null) continue;
    for (const change of changes) change.after = answer.after;
  }
}

export { combineApprovedBindings };

export async function applyInteractiveFixes(
  classified: InteractiveInput,
  directory: string,
  options: InteractiveOptions,
  showFinding: (finding: FixableFinding) => void,
) {
  const { automatic, manual, review, outsideScope } = classified;
  const approved = await askForApprovals(classified, showFinding);
  combineApprovedBindings(approved);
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
