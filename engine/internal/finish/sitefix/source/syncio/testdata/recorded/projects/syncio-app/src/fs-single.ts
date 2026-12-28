import { readFileSync } from 'node:fs';

export async function readSingle(path: string): Promise<string> {
  return readFileSync(path, 'utf8');
}
