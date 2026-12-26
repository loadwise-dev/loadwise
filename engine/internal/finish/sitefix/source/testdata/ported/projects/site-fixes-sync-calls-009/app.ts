import { readFileSync } from 'fs';
import { readFile } from 'fs/promises';
export async function read(path: string) {
  return readFileSync(path);
}