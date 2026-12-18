import { wrapWords } from '../fix/fix-terminal.js';

const findingLine =
  /^((?:\S.*:\d+(?::\d+)? )?\[[a-z][a-z0-9-]*(?: #[0-9a-f-]+)?\] (?:critical|high|medium|low)): (.*)$/;
const groupedCount = /^(.*) \((\d+ findings)\)$/;
const packageHeading = /^-- .+ --$/;
const summaryLine =
  /^\d+ (?:(?:source |graph )?file\(s\)(?: checked| compared)?, \d+ |(?:new |contextual |lower-confidence )?finding\(s\) )/;
const needsReviewHeading = /^Needs review \(lower confidence\): \d+ finding\(s\)$/;
const countedWord =
  /(?<!\d)(\d+) ((?:(?:source|graph|new|contextual|lower-confidence|contract|breaking) )?(?:file|finding|change))\(s\)/g;
const singleWarning = '1 finding(s) are warnings and do not affect the exit code.';
const explanationLabel = '  Why: ';
const maximumWidth = 100;

function explainLines(message: string, columns: number): string[] {
  const width = Math.max(1, Math.min(columns, maximumWidth) - explanationLabel.length);
  const hangingIndent = ' '.repeat(explanationLabel.length);
  return wrapWords(message, width).map((line, index) => (index ? hangingIndent : explanationLabel) + line);
}

/** Lay out the combined report while passing through checker-specific details and commands. */
function formatCheckText(text: string, columns = process.stdout.columns || maximumWidth, title?: string): string {
  const lines: string[] = [];
  const prefix = title ? title + ': ' : '';
  let reportedFindings = false;
  for (const line of text.split('\n')) {
    const finding = findingLine.exec(line);
    if (finding) {
      if (reportedFindings && lines.at(-1)) lines.push('');
      const [, heading, explanation] = finding;
      const group = heading.startsWith('[') ? groupedCount.exec(explanation) : null;
      lines.push(group ? `${heading} (${group[2]})` : heading);
      lines.push(...explainLines(group ? group[1] : explanation, columns));
      reportedFindings = true;
    } else if (packageHeading.test(line)) {
      if (lines.at(-1)) lines.push('');
      lines.push(line);
      reportedFindings = false;
    } else if (
      summaryLine.test(line) ||
      needsReviewHeading.test(line) ||
      /^No (?:new findings in changed lines|changed files to check)\.$/.test(line)
    ) {
      if (reportedFindings && lines.at(-1)) lines.push('');
      lines.push(
        prefix +
          (line === singleWarning
            ? '1 finding is a warning and does not affect the exit code.'
            : line.replaceAll(
                countedWord,
                (_match, count: string, word: string) => `${count} ${word}${count === '1' ? '' : 's'}`,
              )),
      );
      reportedFindings = false;
    } else {
      lines.push(line);
    }
  }
  return lines.join('\n');
}

export { formatCheckText };
