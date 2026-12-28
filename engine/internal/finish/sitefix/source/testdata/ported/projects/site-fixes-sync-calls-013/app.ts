import fs from 'fs';
export async function load(path: string) {
  (function inner() {
    fs.readFileSync(path);
  })();
}