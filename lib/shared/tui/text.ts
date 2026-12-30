import { terminalSafe } from '../system/terminal-safe.js';

const graphemes = new Intl.Segmenter(undefined, { granularity: 'grapheme' });
// Terminals typically give CJK and emoji two cells, even for a joined emoji sequence.
const wide =
  /[\u1100-\u115F\u2329\u232A\u2E80-\uA4CF\uA960-\uA97C\uAC00-\uD7A3\uF900-\uFAFF\uFE10-\uFE19\uFE30-\uFE6F\uFF01-\uFF60\uFFE0-\uFFE6\u{1B000}-\u{1B2FF}\u{20000}-\u{3FFFD}]/u;
const emoji = /\p{Emoji_Presentation}(?!\uFE0E)|\p{Emoji}\uFE0F|[#*0-9]\u20E3/u;
const zeroWidth = /^[\p{Mark}\p{Default_Ignorable_Code_Point}]+$/u;
const complex = /[\p{Mark}\p{Cf}\p{Default_Ignorable_Code_Point}\p{Emoji_Presentation}\u{10000}-\u{10FFFF}]/u;

function segmentWidth(segment: string): number {
  if (zeroWidth.test(segment)) return 0;
  return wide.test(segment) || emoji.test(segment) ? 2 : 1;
}

export function sanitize(text: string): string {
  return terminalSafe(text).replaceAll(/[\r\n\t]+/g, ' ');
}

function measure(text: string, limit: number): { fitted: string; cells: number } {
  if (limit <= 0) return { fitted: '', cells: 0 };
  const prefix = text.slice(0, limit + 1);
  if (!wide.test(prefix) && !complex.test(prefix)) {
    if (text.length <= limit) return { fitted: text, cells: text.length };
    return { fitted: text.slice(0, limit - 1) + '…', cells: limit };
  }
  let cells = 0;
  let clippedEnd = 0;
  let clippedCells = 0;
  for (const { index, segment } of graphemes.segment(text)) {
    cells += segmentWidth(segment);
    if (cells > limit) return { fitted: text.slice(0, clippedEnd) + '…', cells: clippedCells + 1 };
    if (cells < limit) {
      clippedEnd = index + segment.length;
      clippedCells = cells;
    }
  }
  return { fitted: text, cells };
}

export function cellWidth(text: string): number {
  return measure(text, Infinity).cells;
}

export function fit(text: string, width: number): string {
  return measure(text, width).fitted;
}

export function fitTail(text: string, width: number): string {
  if (width <= 0) return '';
  if (!wide.test(text) && !complex.test(text)) {
    return text.length <= width ? text : '…' + text.slice(text.length - width + 1);
  }
  const segments = graphemes.segment(text);
  let cells = 0;
  let clippedStart = text.length;
  let part = segments.containing(text.length - 1);
  while (part) {
    cells += segmentWidth(part.segment);
    if (cells > width) return '…' + text.slice(clippedStart);
    if (cells < width) clippedStart = part.index;
    part = segments.containing(part.index - 1);
  }
  return text;
}

export function padRight(text: string, width: number): string {
  const { fitted, cells } = measure(text, width);
  return fitted + ' '.repeat(Math.max(0, width - cells));
}

// Detail is only shown when there is room for at least one wide grapheme.
export function wrapLine(text: string, width: number, breakAtSpaces = true): string[] {
  if (width < 2 || !text) return [fit(text, width)];
  const lines: string[] = [];
  let start = 0;
  if (!wide.test(text) && !complex.test(text)) {
    while (start + width < text.length) {
      const space = breakAtSpaces ? text.slice(start, start + width + 1).lastIndexOf(' ') : -1;
      const end = start + (space > 0 ? space : width);
      lines.push(text.slice(start, end));
      start = space > 0 ? end + 1 : end;
    }
  } else {
    // Segment once. Keep the cell count after the last break so the next row can reuse it.
    let cells = 0;
    let space = -1;
    let throughSpace = 0;
    for (const { index, segment } of graphemes.segment(text)) {
      const size = segmentWidth(segment);
      cells += size;
      if (breakAtSpaces && segment === ' ') {
        space = index;
        throughSpace = cells;
      }
      if (cells <= width) continue;
      if (space > start) {
        lines.push(text.slice(start, space));
        start = space + 1;
        cells -= throughSpace;
      } else {
        lines.push(text.slice(start, index));
        start = index;
        cells = size;
      }
    }
  }
  if (start < text.length) lines.push(text.slice(start));
  return lines;
}
