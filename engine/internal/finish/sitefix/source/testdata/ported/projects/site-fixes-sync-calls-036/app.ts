import cp from 'node:child_process';
export async function run() {
  cp.execFileSync('git', ['status']);
}