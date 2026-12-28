import { readFileSync, writeFileSync } from 'node:fs';

export async function regenerate(file: string) {
  const text = readFileSync(file);
  writeFileSync(file, text);
}
