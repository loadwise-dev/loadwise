// Writes cli_cases.json: what `loadwise rel migrations` of a built JavaScript checkout printed for each project of
// cli_case_projects.mjs, which cli_cases_test.go compares against.
//
//   node engine/internal/migrationscli/testdata/generate.mjs <built loadwise checkout> <empty scratch folder>
import fs from 'node:fs';
import path from 'node:path';
import { pathToFileURL } from 'node:url';
import projects from './cli_case_projects.mjs';

const [checkout, scratch] = process.argv.slice(2);
if (!scratch) throw new Error('usage: generate.mjs <built loadwise checkout> <empty scratch folder>');
const { run } = await import(pathToFileURL(path.resolve(checkout, 'dist/lib/performance/migrations/cli.js')).href);

const base = fs.realpathSync.native(path.resolve(scratch));
const output = [];
const original = { cwd: process.cwd(), log: console.log, error: console.error };
const cases = [];
for (const [index, project] of projects.entries()) {
  const root = path.join(base, String(index));
  for (const [name, content] of Object.entries(project.files)) {
    const target = path.join(root, name);
    fs.mkdirSync(path.dirname(target), { recursive: true });
    fs.writeFileSync(target, Buffer.isBuffer(content) ? content : Buffer.from(content, 'utf8'));
  }
  const captured = { stdout: '', stderr: '' };
  console.log = (line) => (captured.stdout += line + '\n');
  console.error = (line) => (captured.stderr += line + '\n');
  process.chdir(root);
  const code = await run(project.args);
  process.chdir(original.cwd);
  console.log = original.log;
  console.error = original.error;
  const relocate = (text) => text.replaceAll(root + path.sep, '<root>/').replaceAll(root, '<root>');
  const files = Object.fromEntries(
    Object.entries(project.files).map(([name, content]) => [name, Buffer.from(content).toString('base64')]),
  );
  cases.push({ name: project.name, args: project.args, files, code, stdout: captured.stdout, stderr: relocate(captured.stderr) });
  output.push(`${project.name}: exit ${code}, ${(captured.stdout.match(/"ruleId"/g) ?? []).length} finding(s)`);
}
fs.writeFileSync(path.join(import.meta.dirname, 'cli_cases.json'), JSON.stringify(cases, null, 1) + '\n');
console.log(output.join('\n'));
