import * as disk from 'fs';
export async function load(path: string) {
  const text = disk.readFileSync(path, 'utf8');
  return text;
}