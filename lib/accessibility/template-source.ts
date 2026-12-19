// The text of one file as the tokenizer sees it: a read-only region with offset lookups, plus the small character
// predicates the markup and attribute scanners share.
import type { PositionAt } from './template-element-model.js';

const lineBreak = /\n/g;

function lineStartOffsets(text: string): number[] {
  return [0, ...Array.from(text.matchAll(lineBreak), (newline) => newline.index + 1)];
}

function isWhitespace(character: string | undefined): boolean {
  return character === ' ' || character === '\n' || character === '\t' || character === '\r' || character === '\f';
}

/** Offset after a comment, including HTML's abrupt empty comments, or -1 if unclosed. */
function htmlCommentEnd(text: string, start: number): number {
  const body = start + '<!--'.length;
  if (text[body] === '>') return body + 1;
  if (text.startsWith('->', body)) return body + 2;
  const end = text.indexOf('-->', body);
  return end === -1 ? -1 : end + '-->'.length;
}

/** Offset just after the `>` ending the tag opened at `tagStart`, skipping quoted attribute values; -1 if unterminated. */
function openingTagEnd(text: string, tagStart: number): number {
  let quote = '';
  for (let index = tagStart; index < text.length; index++) {
    const character = text[index];
    if (quote) {
      if (character === quote) quote = '';
    } else if (character === '"' || character === "'") quote = character;
    else if (character === '>') return index + 1;
  }
  return -1;
}

/**
 * The region `[0, end)` of one file. `text` is always the full text of the file, so every position refers to it and a
 * Vue `<template>` block or an inline Angular template is addressed by its region rather than sliced out.
 */
class TemplateSource {
  private readonly lineStarts: number[];
  private readonly lastIndexByNeedle = new Map<string, number>();

  constructor(
    readonly text: string,
    readonly end: number,
    private readonly sourcePosition?: PositionAt,
  ) {
    this.lineStarts = sourcePosition ? [] : lineStartOffsets(text);
  }

  /** The offset of `needle` at or after `from`, or -1 when the region does not hold it. */
  indexWithin(needle: string, from: number): number {
    // Once no `needle` remains past `from`, every later search for it is answered without scanning to the end again.
    let lastIndex = this.lastIndexByNeedle.get(needle);
    if (lastIndex === undefined) {
      lastIndex = this.text.lastIndexOf(needle);
      this.lastIndexByNeedle.set(needle, lastIndex);
    }
    if (from > lastIndex) return -1;
    const index = this.text.indexOf(needle, from);
    return index === -1 || index + needle.length > this.end ? -1 : index;
  }

  /** Consumes `from` up to just past `closer`, or to the region end when it never comes. */
  skipUntil(closer: string, from: number): number {
    const close = this.indexWithin(closer, from);
    return close === -1 ? this.end : close + closer.length;
  }

  /** The 1-based line and column of `offset`, or the caller's mapping when the dialect supplies one. */
  lineAndColumn(offset: number): { line: number; column: number } {
    if (this.sourcePosition) return this.sourcePosition(offset);
    let low = 0;
    let high = this.lineStarts.length - 1;
    while (low < high) {
      const middle = Math.ceil((low + high) / 2);
      if (this.lineStarts[middle] <= offset) low = middle;
      else high = middle - 1;
    }
    return { line: low + 1, column: offset - this.lineStarts[low] + 1 };
  }
}

export { htmlCommentEnd, isWhitespace, lineStartOffsets, openingTagEnd, TemplateSource };
