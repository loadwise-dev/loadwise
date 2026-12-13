// TypeScript also ends a line at U+2028, U+2029 and a lone CR. Site fixes, finding ids, Git changed-line
// ranges and editors count only \n, so a finding is located by \n line starts to stay on the line they read.
import { lineStartsOf } from '../../shared/fix/fix-hunks.js';
import type { LineAndCharacter, SourceFile } from 'typescript';

const otherLineBreak = /\r(?!\n)|[\u2028\u2029]/;
// Null when TypeScript's own line starts already agree. The text of a SourceFile never changes.
const newlineStartsByFile = new WeakMap<SourceFile, readonly number[] | null>();

function newlineStarts(sourceFile: SourceFile): readonly number[] | null {
  let starts = newlineStartsByFile.get(sourceFile);
  if (starts === undefined) {
    starts = otherLineBreak.test(sourceFile.text) ? lineStartsOf(sourceFile.text) : null;
    newlineStartsByFile.set(sourceFile, starts);
  }
  return starts;
}

/** The zero-based line and character of `position`, counting only \n as a line break. */
function newlineLineAndCharacter(sourceFile: SourceFile, position: number): LineAndCharacter {
  const starts = newlineStarts(sourceFile);
  if (!starts) return sourceFile.getLineAndCharacterOfPosition(position);
  let low = 0;
  let high = starts.length - 1;
  while (low < high) {
    const middle = (low + high + 1) >> 1;
    if (starts[middle] <= position) low = middle;
    else high = middle - 1;
  }
  return { line: low, character: position - starts[low] };
}

export { newlineLineAndCharacter };
