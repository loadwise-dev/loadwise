import { readFileSync as load } from 'node:fs';
export async function read(path: string) {
  const text = load(path, 'utf8');
  return text;
}