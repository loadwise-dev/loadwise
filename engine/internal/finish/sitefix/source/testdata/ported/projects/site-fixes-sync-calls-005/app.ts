import { writeFileSync } from 'fs';
export const writer = writeFileSync;
export async function save(path: string, body: string) {
  writeFileSync(path, body);
}