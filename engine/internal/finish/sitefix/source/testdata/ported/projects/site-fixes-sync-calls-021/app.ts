import { readFileSync, writeFileSync } from 'fs'; // eslint-disable-line
export const config = readFileSync('config.json', 'utf8');
export async function save(path: string, body: string) {
  writeFileSync(path, body);
}