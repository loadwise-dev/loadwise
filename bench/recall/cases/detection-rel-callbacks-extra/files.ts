import { closeSync, openSync, readFileSync, writeFileSync, writeSync } from 'node:fs';

export function readSection(path: string) {
  const lines = readFileSync(path, 'utf8').split('\n'); // expect: crlf-unsafe-line-split
  return lines[0] === '[settings]';
}

export function readPortableSection(path: string) {
  const lines = readFileSync(path, 'utf8').split(/\r?\n/); // clean: crlf-unsafe-line-split
  return lines[0] === '[settings]';
}

export function updateHeading(path: string) {
  const text = readFileSync(path, 'utf8');
  writeFileSync(path, text.replace('Draft', 'Approved')); // expect: lossy-same-file-text-rewrite
}

export function writeApprovedCopy(path: string, destination: string) {
  const text = readFileSync(path, 'utf8');
  writeFileSync(destination, text.replace('Draft', 'Approved')); // clean: lossy-same-file-text-rewrite
}

export function appendChunks(path: string, chunks: Uint8Array[]) {
  const descriptor = openSync(path, 'a');
  try {
    for (const chunk of chunks) {
      writeSync(descriptor, chunk); // expect: discarded-file-write-count
    }
  } finally {
    closeSync(descriptor);
  }
}

export function appendCheckedChunks(path: string, chunks: Uint8Array[]) {
  const descriptor = openSync(path, 'a');
  try {
    for (const chunk of chunks) {
      const written = writeSync(descriptor, chunk); // clean: discarded-file-write-count
      if (written !== chunk.byteLength) throw new Error('Incomplete write');
    }
  } finally {
    closeSync(descriptor);
  }
}
