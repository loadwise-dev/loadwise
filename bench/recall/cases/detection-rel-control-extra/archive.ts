import { createReadStream, createWriteStream } from 'node:fs';
import { pipeline } from 'node:stream/promises';
import { createGzip } from 'node:zlib';

export async function compressInPlace(path: string) {
  // expect-next: same-file-stream-truncation
  await pipeline(createReadStream(path), createGzip(), createWriteStream(path));
}

export async function compressToArchive(path: string) {
  // clean-next: same-file-stream-truncation
  await pipeline(createReadStream(path), createGzip(), createWriteStream(path + '.gz'));
}

export function copyArchive(source: string, destination: string) {
  createReadStream(source).pipe(createWriteStream(destination)); // expect: stream-pipe-unhandled-error
}

export async function copyArchiveWithErrorPropagation(source: string, destination: string) {
  await pipeline(createReadStream(source), createWriteStream(destination)); // clean: stream-pipe-unhandled-error
}

export function extractTitles(dump: string) {
  const inserts = /INSERT INTO titles VALUES\s+([\s\S]*?);/gi; // expect: sql-insert-truncated-at-semicolon
  const titles: string[] = [];
  let match: RegExpExecArray | null;
  while ((match = inserts.exec(dump)) !== null) {
    const title = match[1];
    titles.push(title);
  }
  return titles;
}

export function extractQuotedTitles(dump: string) {
  const inserts = /INSERT INTO titles VALUES\s+\('((?:''|[^'])*)'\);/gi; // clean: sql-insert-truncated-at-semicolon
  const titles: string[] = [];
  let match: RegExpExecArray | null;
  while ((match = inserts.exec(dump)) !== null) {
    const title = match[1];
    titles.push(title);
  }
  return titles;
}
