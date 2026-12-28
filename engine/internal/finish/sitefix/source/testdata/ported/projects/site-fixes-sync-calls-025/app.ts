import fs from 'fs';
export async function names(dir: string) {
  return fs.readdirSync(dir)[0];
}