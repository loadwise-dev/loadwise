import { execSync, spawnSync } from 'child_process';
export async function run() {
  const output = execSync('ls');
  execSync('ls', { stdio: 'inherit' });
  spawnSync('ls');
  return output;
}