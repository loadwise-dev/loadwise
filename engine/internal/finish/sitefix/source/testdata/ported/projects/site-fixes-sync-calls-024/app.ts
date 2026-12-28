import { execSync } from 'child_process';
export async function build(directory: string) {
  execSync('npm run build', { cwd: directory });
}