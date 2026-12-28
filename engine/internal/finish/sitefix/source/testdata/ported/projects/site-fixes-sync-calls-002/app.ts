import fs from 'node:fs';
export async function saveAll(items: { path: string; body: string }[]) {
  await Promise.all(items.map(async (item) => {
    fs.writeFileSync(item.path, item.body);
  }));
}