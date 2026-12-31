import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';

const runnerTemp = process.env.RUNNER_TEMP;
const githubEnv = process.env.GITHUB_ENV;
if (!runnerTemp) throw new Error('RUNNER_TEMP is required.');
if (!githubEnv) throw new Error('GITHUB_ENV is required.');

const nodeDir = path.dirname(process.execPath);
const npmCli = [
  process.env.npm_execpath,
  path.join(nodeDir, 'node_modules', 'npm', 'bin', 'npm-cli.js'),
  path.join(nodeDir, '..', 'lib', 'node_modules', 'npm', 'bin', 'npm-cli.js'),
].find((candidate) => candidate && fs.existsSync(candidate));
if (!npmCli) throw new Error(`Could not locate npm-cli.js relative to ${process.execPath}.`);

const major = process.versions.node.split('.')[0];
const pnpmSpec = major === '22' ? 'pnpm@10.34.4' : 'pnpm@12.30.1';
const yarnClassicPrefix = path.join(runnerTemp, 'yarn-classic');
const yarnBerryPrefix = path.join(runnerTemp, 'yarn-berry');
const installOptions = { stdio: 'inherit', timeout: 5 * 60_000 };

execFileSync(process.execPath, [npmCli, 'install', '--global', '--ignore-scripts', pnpmSpec], installOptions);
// pnpm 12 puts its native binary in place with an install script, so that one package's scripts run by name.
execFileSync(process.execPath, [npmCli, 'rebuild', '--global', 'pnpm'], installOptions);
execFileSync(
  process.execPath,
  [npmCli, 'install', '--no-save', '--ignore-scripts', '--prefix', yarnClassicPrefix, 'yarn@1.22.22'],
  installOptions,
);
execFileSync(
  process.execPath,
  [npmCli, 'install', '--no-save', '--ignore-scripts', '--prefix', yarnBerryPrefix, '@yarnpkg/cli-dist@4.19.0'],
  installOptions,
);

const lines = [
  `SMOKE_YARN_CLASSIC=${path.join(yarnClassicPrefix, 'node_modules', 'yarn', 'bin', 'yarn.js')}`,
  `SMOKE_YARN_BERRY=${path.join(yarnBerryPrefix, 'node_modules', '@yarnpkg', 'cli-dist', 'bin', 'yarn.js')}`,
  '',
];
fs.appendFileSync(githubEnv, lines.join('\n'), 'utf8');
