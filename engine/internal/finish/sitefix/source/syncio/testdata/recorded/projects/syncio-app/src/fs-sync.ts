// Note: café — non-ASCII before the call site.
import { readFileSync, writeFileSync } from 'node:fs';
import * as fsNs from 'fs';

export async function readOnce(path: string): Promise<string> {
  return readFileSync(path, 'utf8');
}

export async function readAndWrite(src: string, dst: string): Promise<void> {
  const data = readFileSync(src, 'utf8');
  writeFileSync(dst, data);
}

export async function readWithNs(path: string): Promise<string> {
  return fsNs.readFileSync(path, 'utf8').trim();
}

export async function readFd(fd: number): Promise<Buffer> {
  return readFileSync(fd);
}

export async function readAll(paths: string[]): Promise<string[]> {
  return paths.map((p) => readFileSync(p, 'utf8'));
}
