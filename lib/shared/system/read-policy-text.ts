import fs from 'node:fs';
import type { FileHandle } from 'node:fs/promises';

// A full buffer means the file grew after stat. Keep the bytes already read and
// reserve one byte beyond the limit so a longer file cannot be accepted as a valid prefix.
function growForChangedSize(bytes: Buffer, limit: number): Buffer {
  const expanded = Buffer.alloc(limit + 1);
  bytes.copy(expanded);
  return expanded;
}

export function readPolicyTextSync(descriptor: number, size: bigint, limit: number): string | undefined {
  if (size > limit) return;
  let bytes: Buffer = Buffer.alloc(Number(size) + 1);
  let used = 0;
  while (used <= limit) {
    if (used === bytes.length) bytes = growForChangedSize(bytes, limit);
    const count = fs.readSync(descriptor, bytes, used, bytes.length - used, null);
    if (!count) return bytes.toString('utf8', 0, used);
    used += count;
  }
}

export async function readPolicyText(
  file: FileHandle,
  size: number | bigint,
  limit: number,
  signal: AbortSignal,
): Promise<string | undefined> {
  signal.throwIfAborted();
  if (size > limit) return;
  let bytes: Buffer = Buffer.alloc(Number(size) + 1);
  let used = 0;
  while (used <= limit) {
    if (used === bytes.length) bytes = growForChangedSize(bytes, limit);
    const { bytesRead } = await file.read(bytes, used, bytes.length - used);
    signal.throwIfAborted();
    if (!bytesRead) return bytes.toString('utf8', 0, used);
    used += bytesRead;
  }
}
