import { writeFileSync } from 'fs';
export async function save(path: string, body: string) {
  writeFileSync(path, body);
}