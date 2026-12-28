import fs from 'fs';
export async function check(path: string, fd: number) {
  fs.existsSync(path);
  fs.readFileSync(0);
  fs.writeFileSync(fd, 'x');
  fs.statSync(path, { throwIfNoEntry: false });
  [1].map(() => fs.readFileSync(path));
}