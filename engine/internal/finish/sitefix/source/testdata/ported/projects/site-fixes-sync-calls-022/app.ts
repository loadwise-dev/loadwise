import fs from 'node:fs';
export async function saveAll(items: { path: string; body: string }[]) {
  for (const item of items) {
    fs.writeFileSync(item.path, item.body);
  }
}