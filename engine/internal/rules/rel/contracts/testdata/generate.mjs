// Writes cases.json: what `loadwise rel contracts --json` of a built JavaScript checkout printed for each project,
// which cases_test.go compares against. The projects are those of cases.mjs and the ones already in cases.json
// (recorded from the runs of test/performance/contracts-*.test.ts).
//
//   node engine/internal/rules/rel/contracts/testdata/generate.mjs <built loadwise checkout> <empty scratch folder>
import { execFileSync, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import handWritten from './cases.mjs';

const [checkout, scratch] = process.argv.slice(2);
if (!scratch) throw new Error('usage: generate.mjs <built loadwise checkout> <empty scratch folder>');
const casesFile = path.join(import.meta.dirname, 'cases.json');
const encode = (content) => Buffer.from(content, 'utf8').toString('base64');
const files = (project) => Object.fromEntries(Object.entries(project).map(([name, content]) => [name, encode(content)]));

const written = handWritten.map((project) => ({ ...project, before: files(project.before), after: files(project.after) }));
const recorded = fs.existsSync(casesFile)
  ? JSON.parse(fs.readFileSync(casesFile, 'utf8')).filter((one) => one.name.startsWith('recorded '))
  : [];
const base = fs.realpathSync.native(path.resolve(scratch));
const bin = path.resolve(checkout, 'dist/bin/loadwise.js');

function write(root, project) {
  for (const [name, content] of Object.entries(project)) {
    fs.mkdirSync(path.dirname(path.join(root, name)), { recursive: true });
    fs.writeFileSync(path.join(root, name), Buffer.from(content, 'base64'));
  }
}

const cases = [];
for (const [index, project] of [...written, ...recorded].entries()) {
  const root = path.join(base, String(index));
  fs.mkdirSync(root, { recursive: true });
  const git = (...args) => execFileSync('git', ['-C', root, ...args], { stdio: 'ignore' });
  git('init', '-q');
  git('config', 'core.autocrlf', 'false');
  write(root, project.before);
  git('add', '-A');
  git('-c', 'user.name=t', '-c', 'user.email=t@t', 'commit', '-q', '--allow-empty', '-m', 'old');
  for (const name of Object.keys(project.before)) if (!(name in project.after)) fs.rmSync(path.join(root, name));
  write(root, project.after);
  const cwd = path.join(root, project.directory);
  const run = spawnSync(process.execPath, [bin, 'rel', 'contracts', '--changed-since', 'HEAD', '--json'], {
    cwd,
    encoding: 'utf8',
    env: { ...process.env, LOADWISE_ENGINE: 'js' },
  });
  if (!run.stdout) {
    console.log(`${project.name}: no report (${run.stderr.trim()})`);
    continue;
  }
  const report = JSON.parse(run.stdout);
  const findings = report.findings.map(({ ruleId, line, column, message, file }) => ({ ruleId, line, column, message, file }));
  const stderr = run.stderr
    .split('\n')
    .filter((line) => line && !/^\(node:\d+\)|--trace-warnings|^Loadwise agent review:/.test(line))
    .map((line) => line.replaceAll(cwd + path.sep, '<root>/'));
  const { name, directory, before, after } = project;
  cases.push({ name, directory, before, after, scannedFiles: report.scannedFiles, incomplete: !!report.incomplete, findings, stderr });
}
fs.writeFileSync(casesFile, JSON.stringify(cases, null, 1) + '\n');
console.log(`${cases.length} cases, ${cases.reduce((sum, one) => sum + one.findings.length, 0)} findings`);
