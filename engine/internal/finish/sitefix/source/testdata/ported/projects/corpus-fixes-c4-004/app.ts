import { readFileSync } from 'node:fs';

export async function load(file: string) {
  return readFileSync(file);
}
