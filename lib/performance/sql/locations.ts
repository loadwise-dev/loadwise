import type { SourcePosition } from '../types/source-position.js';

// Positions are 1-based line and 1-based UTF-16 column (what editors and the TypeScript API
// report).

interface PositionIndex {
  fromCharOffset(charOffset: number): SourcePosition;
  byteToCharOffset(byteOffset: number): number;
  fromByteOffset(byteOffset: number): SourcePosition;
}

function collectLineStarts(text: string) {
  const lineStartChars = [0];
  const lineStartBytes = [0];
  let byteOffset = 0;
  for (let index = 0; index < text.length; index++) {
    const code = text.charCodeAt(index);
    if (code < 0x80) byteOffset += 1;
    else if (code < 0x800) byteOffset += 2;
    else if (code >= 0xd800 && code <= 0xdbff) {
      // A surrogate pair is one 4-byte UTF-8 sequence.
      byteOffset += 4;
      index += 1;
    } else byteOffset += 3;
    if (code === 10) {
      lineStartChars.push(index + 1);
      lineStartBytes.push(byteOffset);
    }
  }
  return { lineStartChars, lineStartBytes, totalBytes: byteOffset };
}

function findLineIndex(lineStarts: readonly number[], offset: number): number {
  let low = 0;
  let high = lineStarts.length - 1;
  while (low < high) {
    const middle = (low + high + 1) >> 1;
    if (lineStarts[middle] <= offset) low = middle;
    else high = middle - 1;
  }
  return low;
}

function utf8Length(codePoint: number): number {
  if (codePoint < 0x80) return 1;
  if (codePoint < 0x800) return 2;
  return codePoint < 0x10000 ? 3 : 4;
}

// Precomputed once per file so each lookup is a binary search plus a walk within one line.
function createPositionIndex(text: string): PositionIndex {
  const { lineStartChars, lineStartBytes, totalBytes } = collectLineStarts(text);

  function fromCharOffset(charOffset: number): SourcePosition {
    const clamped = Math.max(0, Math.min(charOffset, text.length));
    const lineIndex = findLineIndex(lineStartChars, clamped);
    return { line: lineIndex + 1, column: clamped - lineStartChars[lineIndex] + 1 };
  }

  function byteToCharOffset(byteOffset: number): number {
    if (byteOffset >= totalBytes) return text.length;
    const lineIndex = findLineIndex(lineStartBytes, Math.max(0, byteOffset));
    let bytes = lineStartBytes[lineIndex];
    let charOffset = lineStartChars[lineIndex];
    while (charOffset < text.length && bytes < byteOffset) {
      const codePoint = text.codePointAt(charOffset) ?? 0;
      bytes += utf8Length(codePoint);
      charOffset += codePoint > 0xffff ? 2 : 1;
    }
    return charOffset;
  }

  return {
    fromCharOffset,
    byteToCharOffset,
    fromByteOffset: (byteOffset: number) => fromCharOffset(byteToCharOffset(byteOffset)),
  };
}

export { createPositionIndex, findLineIndex };
