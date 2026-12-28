import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';

const [tag, runnerTemp, workspace] = process.argv.slice(2);
if (!tag || !runnerTemp || !workspace) {
  throw new Error('Usage: smoke-release-tarballs.mjs <tag> <runner-temp> <workspace>');
}

const version = tag.replace(/^v/, '');
const smokeDir = path.join(runnerTemp, 'engine-smoke');
fs.mkdirSync(smokeDir, { recursive: true });
fs.writeFileSync(
  path.join(smokeDir, 'package.json'),
  JSON.stringify({ name: 'loadwise-engine-smoke', version: '1.0.0', private: true }) + '\n',
  'utf8',
);

const npmCommand = process.platform === 'win32' ? 'npm.cmd' : 'npm';
const loadwiseTarball = path.join(runnerTemp, 'release-package', `loadwise-${version}.tgz`);
const engineTarball = path.join(runnerTemp, 'engine-packages', `loadwise-engine-linux-x64-${version}.tgz`);

execFileSync(
  npmCommand,
  ['install', '--ignore-scripts', '--no-audit', '--no-fund', '--no-package-lock', loadwiseTarball, engineTarball],
  { cwd: smokeDir, stdio: 'inherit' },
);

const engineBin = path.join(smokeDir, 'node_modules', '@loadwise', 'engine-linux-x64', 'bin', 'loadwise-engine');
execFileSync(engineBin, ['hello'], { cwd: smokeDir, stdio: 'inherit' });
execFileSync(npmCommand, ['exec', '--no', '--', 'loadwise', 'check', path.join(workspace, 'examples', 'clean')], {
  cwd: smokeDir,
  stdio: 'inherit',
});
