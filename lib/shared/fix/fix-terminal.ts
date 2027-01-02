import { changedRows } from './fix-presentation-rows.js';

function commonIndentation(removed: string[], added: string[]): number {
  let prefix: string | undefined;
  for (const lines of [removed, added]) {
    for (const line of lines) {
      if (!line.trim()) continue;
      prefix ??= /^[ \t]*/.exec(line)?.[0] ?? '';
      let shared = 0;
      while (shared < prefix.length && line[shared] === prefix[shared]) shared++;
      if (!shared) return 0;
      prefix = prefix.slice(0, shared);
    }
  }
  return prefix?.length ?? 0;
}

// Unchanged lines at either end print as context, so the reader sees exactly which lines change.
function diffLines(before: string, after: string): string[] {
  const removed = before.split('\n');
  const added = after.split('\n');
  const { first, beforeEnd, afterEnd } = changedRows(removed, added);
  const indentation = commonIndentation(removed, added);
  const rows: string[] = [];
  function append(lines: string[], start: number, end: number, marker: string) {
    for (let index = start; index < end; index++) {
      const line = lines[index];
      const changedWhitespace = marker !== '  ' && !line.trim();
      rows.push('    ' + marker + (changedWhitespace ? line : line.slice(indentation)));
    }
  }
  append(removed, 0, first, '  ');
  append(removed, first, beforeEnd, '- ');
  append(added, first, afterEnd, '+ ');
  append(removed, beforeEnd, removed.length, '  ');
  return rows;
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

export { diffLines, labelledLines, wrapWords };
