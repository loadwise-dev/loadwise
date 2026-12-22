import fs from 'node:fs';
export async function save(path: string, body: string) {
  fs.writeFileSync(path, body, 'utf8');
}