import { readFileSync } from 'fs';
const readFile = (path: string) => path;
export async function read(path: string) {
  readFile(path);
  return readFileSync(path);
}