import fs from 'node:fs';
import { isUtf8 } from 'node:buffer';

const MAX_EVIDENCE_BYTES = 128 * 1024 * 1024;
const BINARY_SNIFF_BYTES = 4096;
const BYTES_PER_MEBIBYTE = 1024 * 1024;
const LEADING_BYTE_ORDER_MARK = /^\u{FEFF}/u;
const TRAILING_CUT_LENGTHS = [0, 1, 2, 3];

function formatMebibytes(bytes: number) {
  return `${(bytes / BYTES_PER_MEBIBYTE).toFixed(1)} MiB`;
}

const UTF16_BYTE_ORDER_MARKS = [
  [0xff, 0xfe],
  [0xfe, 0xff],
];
const MAX_TEXT_CONTROL_FRACTION = 0.1;
const TEXT_CONTROL_BYTES = new Set([0x09, 0x0a, 0x0d]);
const FIRST_PRINTABLE_BYTE = 0x20;
const DELETE_BYTE = 0x7f;
const READ_CHUNK_BYTES = BYTES_PER_MEBIBYTE;

function hasUtf16ByteOrderMark(content: Buffer) {
  return UTF16_BYTE_ORDER_MARKS.some((mark) => mark.every((byte, index) => content[index] === byte));
}

function isControlByte(byte: number) {
  return (byte < FIRST_PRINTABLE_BYTE && !TEXT_CONTROL_BYTES.has(byte)) || byte === DELETE_BYTE;
}

// OTLP protobuf starts with a field tag and holds raw ids, so it is not text. Telling it apart
// from damaged JSON lets the message say what to export instead. Text in another encoding (Latin-1,
// or the UTF-16 PowerShell writes) is not binary, so it gets the UTF-8 hint instead.
function looksLikeBinary(content: Buffer) {
  if (hasUtf16ByteOrderMark(content)) return false;
  const head = content.subarray(0, BINARY_SNIFF_BYTES);
  if (head.includes(0)) return true;
  // The sniffed window can end inside a multibyte character of valid text.
  if (head.length === content.length) {
    if (isUtf8(head)) return false;
  } else if (TRAILING_CUT_LENGTHS.some((cut) => isUtf8(head.subarray(0, head.length - cut)))) return false;
  const controlBytes = head.reduce((count, byte) => count + (isControlByte(byte) ? 1 : 0), 0);
  return controlBytes / head.length > MAX_TEXT_CONTROL_FRACTION;
}

function oversizedMessage(label: string, size?: number) {
  const found = size === undefined ? 'is' : `is ${formatMebibytes(size)},`;
  return `${label} file ${found} over the ${formatMebibytes(MAX_EVIDENCE_BYTES)} limit. Export a smaller time window and try again.`;
}

// Reads at most the cap plus one byte, so a file that grows after the size check still cannot
// be loaded in full.
function readCapped(descriptor: number, label: string) {
  const chunks: Buffer[] = [];
  let total = 0;
  while (total <= MAX_EVIDENCE_BYTES) {
    const chunk = Buffer.allocUnsafe(Math.min(READ_CHUNK_BYTES, MAX_EVIDENCE_BYTES + 1 - total));
    const bytesRead = fs.readSync(descriptor, chunk, 0, chunk.length, null);
    if (bytesRead === 0) return Buffer.concat(chunks, total);
    chunks.push(chunk.subarray(0, bytesRead));
    total += bytesRead;
  }
  throw new Error(oversizedMessage(label));
}

function readEvidenceBytes(filename: string, label: string) {
  const descriptor = fs.openSync(filename, 'r');
  try {
    const stats = fs.fstatSync(descriptor);
    if (!stats.isFile()) {
      throw new Error(`${label} file is not a regular file. Pass an exported JSON file.`);
    }
    if (stats.size > MAX_EVIDENCE_BYTES) throw new Error(oversizedMessage(label, stats.size));
    return readCapped(descriptor, label);
  } finally {
    fs.closeSync(descriptor);
  }
}

/**
 * Reads a trace or query plan export. The descriptor is checked once and the read is bounded, so
 * an oversized, growing or endless file fails without being held in memory.
 */
function readEvidenceJson(filename: string, label: string): unknown {
  const content = readEvidenceBytes(filename, label);
  if (looksLikeBinary(content)) {
    throw new Error(`${label} file is not JSON. Binary OTLP protobuf is not supported; export the data as JSON.`);
  }
  if (!isUtf8(content)) throw new Error(`${label} file must be UTF-8 encoded JSON.`);
  try {
    return JSON.parse(content.toString('utf8').replace(LEADING_BYTE_ORDER_MARK, ''));
  } catch (error) {
    if (error instanceof SyntaxError) {
      throw new Error(`${label} file contains invalid JSON.`, { cause: error });
    }
    throw error;
  }
}

export { MAX_EVIDENCE_BYTES, readEvidenceJson };
