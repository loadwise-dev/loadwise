// The bounded read of an HTML file. A file over the 1 MiB limit is read again without its data islands: the text of
// `<script type="application/json">` style blocks and the payload of long `data:` attribute values. Those bytes are not
// markup, so no finding can point into them. Every newline stays, and a removal never shifts later text on its own line,
// so every line and column outside the removed bytes is unchanged. Byte offsets after a removal do shift.
import fs from 'node:fs';
import { readBoundedSourceBytes } from './component-source.js';

const maxHtmlSourceBytes = 8 * 1024 * 1024;
const minDataUriPayloadBytes = 1024;
const rawTextElements = new Set(['script', 'style', 'textarea', 'title']);

const lessThan = 0x3c;
const greaterThan = 0x3e;
const slash = 0x2f;
const equals = 0x3d;
const newline = 0x0a;

function isSpace(byte: number | undefined): boolean {
  return byte === 0x20 || byte === 0x09 || byte === 0x0a || byte === 0x0c || byte === 0x0d;
}

function isLetter(byte: number | undefined): boolean {
  return byte !== undefined && ((byte >= 0x41 && byte <= 0x5a) || (byte >= 0x61 && byte <= 0x7a));
}

function isTagNameByte(byte: number | undefined): boolean {
  return isLetter(byte) || (byte !== undefined && ((byte >= 0x30 && byte <= 0x39) || byte === 0x2d));
}

function lowerAscii(bytes: Buffer, start: number, end: number): string {
  return bytes.toString('latin1', start, end).toLowerCase();
}

interface StartTag {
  /** The offset after the closing `>`. */
  end: number;
  type?: string;
  /** Payload spans of `data:` attribute values: [payload start, closing quote]. */
  dataUris: [number, number][];
}

/** The start tag whose name ends at `at`, or undefined when its `>` or a quote never closes. */
function readStartTag(bytes: Buffer, at: number): StartTag | undefined {
  const tag: StartTag = { end: -1, dataUris: [] };
  let index = at;
  for (;;) {
    while (isSpace(bytes[index]) || bytes[index] === slash) index++;
    if (index >= bytes.length) return;
    if (bytes[index] === greaterThan) {
      tag.end = index + 1;
      return tag;
    }
    const nameStart = index;
    index++;
    while (index < bytes.length && !isSpace(bytes[index]) && ![slash, greaterThan, equals].includes(bytes[index]))
      index++;
    const name = lowerAscii(bytes, nameStart, index);
    while (isSpace(bytes[index])) index++;
    if (bytes[index] !== equals) continue;
    index++;
    while (isSpace(bytes[index])) index++;
    const quote = bytes[index];
    let valueStart: number;
    let valueEnd: number;
    if (quote === 0x22 || quote === 0x27) {
      valueStart = index + 1;
      valueEnd = bytes.indexOf(quote, valueStart);
      if (valueEnd === -1) return;
      index = valueEnd + 1;
      if (lowerAscii(bytes, valueStart, Math.min(valueStart + 5, valueEnd)) === 'data:') {
        const comma = bytes.subarray(valueStart, valueEnd).indexOf(0x2c);
        if (comma !== -1) tag.dataUris.push([valueStart + comma + 1, valueEnd]);
      }
    } else {
      valueStart = index;
      while (index < bytes.length && !isSpace(bytes[index]) && bytes[index] !== greaterThan) index++;
      valueEnd = index;
    }
    if (name === 'type' && tag.type === undefined) tag.type = lowerAscii(bytes, valueStart, valueEnd);
  }
}

/** The offset of the end tag `</name` that closes a raw text element, or -1. */
function rawTextEnd(bytes: Buffer, name: string, from: number): number {
  for (let index = bytes.indexOf('</', from); index !== -1; index = bytes.indexOf('</', index + 2)) {
    const after = index + 2 + name.length;
    if (
      lowerAscii(bytes, index + 2, after) === name &&
      (after >= bytes.length || isSpace(bytes[after]) || bytes[after] === slash || bytes[after] === greaterThan)
    )
      return index;
  }
  return -1;
}

// Scanned by index because a regular expression anchored at the end takes quadratic time on long runs of spaces.
function trimSpaces(text: string): string {
  let start = 0;
  let end = text.length;
  while (start < end && isSpace(text.charCodeAt(start))) start++;
  while (end > start && isSpace(text.charCodeAt(end - 1))) end--;
  return text.slice(start, end);
}

/** Whether the script type marks a data block the browser never runs. */
function isDataBlockType(type: string | undefined): boolean {
  if (type === undefined) return false;
  const essence = trimSpaces(type.split(';')[0]);
  return (
    essence === 'application/json' ||
    essence === 'text/json' ||
    (essence.startsWith('application/') && essence.endsWith('+json'))
  );
}

/** Whether the rest of the line from `at` holds only spaces after an optional tag end. */
function quietLineTail(bytes: Buffer, at: number, allowTagEnd: boolean): boolean {
  let index = at;
  if (allowTagEnd) {
    while (index < bytes.length && bytes[index] !== newline && isSpace(bytes[index])) index++;
    if (bytes[index] === slash) index++;
    if (bytes[index] === greaterThan) index++;
  }
  for (; index < bytes.length && bytes[index] !== newline; index++) if (!isSpace(bytes[index])) return false;
  return true;
}

/**
 * The span of [start, end) to drop. When later text shares the span's last line, that line's part of the span stays,
 * so the text keeps its column.
 */
function removableSpan(bytes: Buffer, start: number, end: number, quietTail: boolean): [number, number] | undefined {
  if (quietTail) return end > start ? [start, end] : undefined;
  const lastNewline = bytes.lastIndexOf(newline, end - 1);
  return lastNewline >= start ? [start, lastNewline + 1] : undefined;
}

/** The spans of data the analysis never reads, in source order. */
function dataSpans(bytes: Buffer): [number, number][] {
  const spans: [number, number][] = [];
  let index = 0;
  while (index < bytes.length) {
    const open = bytes.indexOf(lessThan, index);
    if (open === -1) break;
    if (bytes.toString('latin1', open, open + 4) === '<!--') {
      const close = bytes.indexOf('-->', open + 4);
      if (close === -1) break;
      index = close + 3;
      continue;
    }
    let nameEnd = open + 1;
    if (!isLetter(bytes[nameEnd])) {
      index = open + 1;
      continue;
    }
    while (isTagNameByte(bytes[nameEnd])) nameEnd++;
    const tag = readStartTag(bytes, nameEnd);
    if (!tag) break;
    for (const [payloadStart, quote] of tag.dataUris) {
      if (quote - payloadStart < minDataUriPayloadBytes) continue;
      const span = removableSpan(bytes, payloadStart, quote, quietLineTail(bytes, quote + 1, true));
      if (span) spans.push(span);
    }
    index = tag.end;
    const name = lowerAscii(bytes, open + 1, nameEnd);
    if (!rawTextElements.has(name)) continue;
    const close = rawTextEnd(bytes, name, tag.end);
    if (close === -1) break;
    if (name === 'script' && isDataBlockType(tag.type)) {
      const closeEnd = bytes.indexOf(greaterThan, close);
      const quiet = closeEnd !== -1 && quietLineTail(bytes, closeEnd + 1, false);
      const span = removableSpan(bytes, tag.end, close, quiet);
      if (span) spans.push(span);
    }
    index = close;
  }
  return spans;
}

/** The HTML without its data islands, keeping each newline in place; undefined when nothing fits within `limit`. */
export function compactHtmlDataBlocks(bytes: Buffer, limit: number): Buffer | undefined {
  if (bytes.length > maxHtmlSourceBytes) return;
  const spans = dataSpans(bytes);
  if (!spans.length) return;
  const parts: Buffer[] = [];
  let kept = 0;
  let length = 0;
  for (const [start, end] of spans) {
    parts.push(bytes.subarray(kept, start));
    length += start - kept;
    for (
      let index = bytes.indexOf(newline, start);
      index !== -1 && index < end;
      index = bytes.indexOf(newline, index + 1)
    ) {
      parts.push(bytes.subarray(index, index + 1));
      length++;
    }
    kept = end;
  }
  parts.push(bytes.subarray(kept));
  length += bytes.length - kept;
  return length > limit ? undefined : Buffer.concat(parts, length);
}

function readOversizedHtml(descriptor: number, size: number, limit: number): Buffer | undefined {
  if (size > maxHtmlSourceBytes) return;
  const bytes = Buffer.alloc(size);
  let length = 0;
  while (length < size) {
    const read = fs.readSync(descriptor, bytes, length, size - length, null);
    if (read === 0) return;
    length += read;
  }
  return compactHtmlDataBlocks(bytes, limit);
}

export function readHtmlSource(file: string): string {
  return readBoundedSourceBytes(file, 'HTML', readOversizedHtml).toString('utf8');
}
