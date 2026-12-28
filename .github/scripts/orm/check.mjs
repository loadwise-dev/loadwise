import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import { packages } from './samples.mjs';

const root = path.resolve(import.meta.dirname, '../../..');
const compiler = path.join(root, 'node_modules/typescript/bin/tsc');
const cli = path.join(root, 'dist/bin/loadwise.js');
export const installArgs = [
  'install',
  '--ignore-scripts',
  '--no-bin-links',
  '--no-audit',
  '--no-fund',
  '--no-package-lock',
];

export function releases(pins, tags) {
  if (!tags.latest) throw new Error('Registry response has no latest version');
  const versions = new Set([...pins, tags.latest]);
  if (tags.next !== undefined) versions.add(tags.next);
  for (const version of versions)
    if (!/^\d+\.\d+\.\d+(?:-[\w.-]+)?$/.test(version)) throw new Error('Expected an exact package version');
  return [...versions];
}

export function verifyReport(report, samples, checker = 'perf') {
  if (
    report.skippedFiles?.length ||
    report.scannedFiles !== Object.keys(samples).length ||
    !Array.isArray(report.findings)
  )
    throw new Error(`${checker} coverage incomplete`);
  for (const [file, sample] of Object.entries(samples)) {
    if ((sample.checker ?? 'perf') !== checker) continue;
    const matches = report.findings.some(
      (finding) => path.normalize(finding.file) === file && finding.ruleId === (sample.rule ?? sample.forbidden),
    );
    if (sample.rule && !matches) throw new Error(`${file} missing ${sample.rule}`);
    if (sample.forbidden && matches) throw new Error(`${file} unexpected ${sample.forbidden}`);
  }
}

function command(cwd, executable, args, findingExit = false) {
  try {
    return execFileSync(executable, args, {
      cwd,
      encoding: 'utf8',
      timeout: 120_000,
      stdio: ['ignore', 'pipe', 'inherit'],
    });
  } catch (error) {
    if (findingExit && error.status === 1 && !error.signal) return error.stdout;
    if (error.stdout) console.error(error.stdout);
    throw error;
  }
}

function checkVersion(name, version, { peers, samples }) {
  const project = fs.mkdtempSync(path.join(process.env.RUNNER_TEMP, 'orm-'));
  const dependencies = { '@types/node': '26.6.12', ...peers, [name]: version };
  const manifest = { private: true, type: 'module', dependencies };
  fs.writeFileSync(path.join(project, 'package.json'), JSON.stringify(manifest));
  command(project, 'npm', installArgs);
  const installed = JSON.parse(fs.readFileSync(path.join(project, 'node_modules', name, 'package.json'), 'utf8'));
  if (installed.version !== version || installed.name !== name) throw new Error('Unexpected installed package');

  // Only our own generated inputs are scan roots. Resolve the real declarations from the parent.
  const src = path.join(project, 'src');
  fs.mkdirSync(src);
  if (name === '@prisma/orm-postgres')
    fs.copyFileSync(new URL('./contract.d.ts', import.meta.url), path.join(project, 'contract.d.ts'));
  if (name === '@prisma/orm-sqlite')
    fs.copyFileSync(new URL('./sqlite-contract.ts', import.meta.url), path.join(project, 'contract.ts'));
  for (const [file, sample] of Object.entries(samples)) fs.writeFileSync(path.join(src, file), sample.source);
  const compilerOptions = {
    strict: true,
    target: 'es2024',
    module: 'esnext',
    moduleResolution: 'bundler',
    types: ['node'],
    skipLibCheck: true,
    noEmit: true,
  };
  fs.writeFileSync(path.join(src, 'tsconfig.json'), JSON.stringify({ compilerOptions }));
  command(src, process.execPath, [compiler, '-p', '.']);
  for (const checker of new Set(Object.values(samples).map((sample) => sample.checker ?? 'perf'))) {
    const output = command(src, process.execPath, [cli, checker, '-p', '.', '--all-findings', '--json'], true);
    verifyReport(JSON.parse(output), samples, checker);
  }
}

function main() {
  if (process.env.GITHUB_ACTIONS !== 'true' || process.env.GITHUB_EVENT_NAME !== 'schedule')
    throw new Error('Only the scheduled compatibility workflow installs library versions.');
  const failures = [];
  for (const [name, probe] of Object.entries(packages)) {
    let versions = probe.pins;
    try {
      const tags = command(root, 'npm', ['view', name, 'dist-tags', '--json', '--ignore-scripts']);
      versions = releases(probe.pins, JSON.parse(tags));
    } catch (error) {
      failures.push(`${name} registry metadata: ${error.message}`);
    }
    for (const version of versions) {
      console.log(`Checking ${name}@${version}`);
      try {
        checkVersion(name, version, probe);
      } catch (error) {
        failures.push(`${name}@${version}: ${error.message}`);
      }
    }
  }
  if (failures.length) throw new Error(failures.join('\n'));
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) main();
