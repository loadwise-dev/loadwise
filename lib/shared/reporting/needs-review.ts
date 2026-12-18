import type { Finding } from '../types.js';

type PrintLine = (line: string) => void;

/** The line that tells a reader findings were held back as contextual, and how to see them. */
function hiddenFindingsLine(count: number, { triage }: { triage: boolean }): string {
  const showThem = `${count} lower-confidence finding(s) hidden: add --all-findings to show them`;
  return triage ? `${showThem}, or run \`loadwise agent triage\` to have them checked.` : `${showThem}.`;
}

function needsReviewHeading(count: number): string {
  return `Needs review (lower confidence): ${count} finding(s)`;
}

/**
 * Prints the default findings, then the shown contextual ones under their own heading, so a reader can tell what
 * counts toward the exit code from what only needs a look. Without `showContextual` nothing is split.
 */
function printFindingSections(
  findings: Finding[],
  showContextual: boolean | undefined,
  printGroup: (group: Finding[]) => void,
  print: PrintLine,
): void {
  const needsReview = showContextual ? findings.filter((finding: Finding) => finding.contextualReason) : [];
  printGroup(needsReview.length ? findings.filter((finding: Finding) => !finding.contextualReason) : findings);
  if (!needsReview.length) return;
  print(needsReviewHeading(needsReview.length));
  printGroup(needsReview);
}

export { hiddenFindingsLine, printFindingSections };
