import { changedRows, lineHunks } from './fix-presentation-rows.js';
import * as readline from 'node:readline/promises';
// A line of a diff: its marker and the line's text.
type DiffRow = [marker: string, line: string];

function openChoicePrompt() {
  const reader = readline.createInterface({ input: process.stdin, output: process.stdout });
  const lines = reader[Symbol.asyncIterator]();
  let interrupted = false;
  // Ctrl+C closes the prompt like end-of-input, so the caller needs this flag to tell the two apart.
  reader.on('SIGINT', () => {
    interrupted = true;
    reader.close();
  });
  return {
    get interrupted() {
      return interrupted;
    },
    async ask(prompt: string, allowAll = true): Promise<string> {
      for (;;) {
        process.stdout.write(prompt);
        const line = await lines.next();
        if (line.done) return 'q';
        const answer = line.value.trim().toLowerCase();
        if (['y', 'n', 'q'].includes(answer) || (allowAll && answer === 'a')) return answer;
        if (answer === '') return 'n';
      }
    },
    close() {
      reader.close();
    },
  };
}

// Unlike q, an interruption cancels approvals that have not been written yet.
async function askChoice(needsReview: boolean): Promise<string | undefined> {
  const reader = openChoicePrompt();
  try {
    const answer = await reader.ask(
      needsReview
        ? '  Apply this review-marked fix? [y]es / [n]o / [q]uit: '
        : '  Apply this fix? [y]es / [n]o / [a]ll remaining / [q]uit: ',
      !needsReview,
    );
    return reader.interrupted ? undefined : answer;
  } finally {
    reader.close();
  }
}

function indentationWidth(line: string): number {
  return /^[ \t]*/.exec(line)?.[0].length ?? 0;
}

// Unchanged lines at either end print as context, so the reader sees exactly which lines change.
function diffLines(before: string, after: string): string[] {
  const removed = before.split('\n');
  const added = after.split('\n');
  let prefix = 0;
  while (prefix < removed.length && prefix < added.length && removed[prefix] === added[prefix]) prefix++;
  let suffix = 0;
  while (
    suffix < removed.length - prefix &&
    suffix < added.length - prefix &&
    removed.at(-1 - suffix) === added.at(-1 - suffix)
  )
    suffix++;
  const rows: DiffRow[] = [
    ...removed.slice(0, prefix).map((line: string): DiffRow => ['  ', line]),
    ...removed.slice(prefix, removed.length - suffix).map((line: string): DiffRow => ['- ', line]),
    ...added.slice(prefix, added.length - suffix).map((line: string): DiffRow => ['+ ', line]),
    ...removed.slice(removed.length - suffix).map((line: string): DiffRow => ['  ', line]),
  ];
  const indentation = Math.min(...rows.filter(([, line]) => line.trim()).map(([, line]) => indentationWidth(line)));
  return rows.map(([marker, line]) => '    ' + marker + line.slice(indentation));
}

// Breaks text into lines of at most `width` characters at spaces; a word longer than `width` keeps
// its own line.
function wrapWords(text: string, width: number): string[] {
  const lines: string[] = [];
  let line = '';
  for (const word of text.split(/\s+/).filter(Boolean)) {
    if (line && line.length + 1 + word.length > width) {
      lines.push(line);
      line = word;
    } else line = line ? `${line} ${word}` : word;
  }
  if (line) lines.push(line);
  return lines;
}

const terminalNoteWidth = 100;

// A labelled note as indented lines, continuation lines aligned under the text after the label.
function labelledLines(label: string, text: string, indentation = '  '): string[] {
  const head = `${indentation}${label}: `;
  const hanging = ' '.repeat(head.length);
  return wrapWords(text, terminalNoteWidth - head.length).map((line, index) => (index ? hanging : head) + line);
}

// Keep line terminators while comparing so the preview also shows a missing final newline.
function* previewDiff(before: string, after: string): Generator<string> {
  const lines = (text: string) => text.match(/(?:[^\n]*\n)|(?:[^\n]+$)/g) ?? [];
  const removed = lines(before);
  const added = lines(after);
  let hunks = lineHunks(removed, added);
  if (!hunks) {
    const { first, beforeEnd, afterEnd } = changedRows(removed, added);
    hunks = [{ start: first, end: beforeEnd, rows: added.slice(first, afterEnd) }];
  }
  let offset = 0;
  for (const { start, end, rows } of hunks) {
    const count = end - start;
    yield `@@ -${start + Number(count > 0)},${count} +${start + offset + Number(rows.length > 0)},${rows.length} @@`;
    yield* patchLines('-', removed.slice(start, end));
    yield* patchLines('+', rows);
    offset += rows.length - count;
  }
}

function* patchLines(marker: string, lines: readonly string[]): Generator<string> {
  for (const line of lines) {
    yield marker + line.replace(/\r?\n$/, '');
    if (!line.endsWith('\n')) yield '\\ No newline at end of file';
  }
}
export { previewDiff, askChoice, openChoicePrompt, diffLines, labelledLines, wrapWords };
