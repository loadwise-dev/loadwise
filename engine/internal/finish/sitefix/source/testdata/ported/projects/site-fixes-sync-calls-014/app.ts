import fs from 'fs';
export async function load(path: string) {
  return fs.readFileSync(path).toString();
}