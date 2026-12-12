import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { withoutListEntries } from '../../../lib/maintainability/unused/module-usage-named-exports.js';
import { tempProject } from '../../shared/temp-project.js';
import type { Finding } from '../../../lib/shared/types.js';

const cli = path.resolve(import.meta.dirname, '../../../bin/loadwise.js');

function run(directory: string, ...args: string[]) {
  return spawnSync(process.execPath, [cli, ...args], { cwd: directory, encoding: 'utf8', windowsHide: true });
}

function unusedExportIds(directory: string, names: readonly string[]): string[] {
  const scan = run(directory, 'maint', '.', '--json');
  assert.ok(scan.stdout, scan.stderr);
  const report: { findings: Finding[] } = JSON.parse(scan.stdout);
  return names.map((name) => {
    const finding = report.findings.find(({ ruleId, exportName }) => ruleId === 'unused-export' && exportName === name);
    assert.ok(finding?.id, name);
    assert.ok(finding.fix, name);
    return finding.id;
  });
}

function project(context: TestContext, exportLine: string, used?: string): string {
  return tempProject(context, {
    'package.json': '{"name":"fixture-private-app","private":true,"type":"module"}',
    'src/index.mjs': used
      ? `import { ${used} } from './helpers.mjs'; console.log(${used});`
      : "import './helpers.mjs';",
    'src/helpers.mjs': [
      'const first = 1;',
      'const second = 2;',
      'const keep = 3;',
      exportLine,
      'console.log(first + second);',
    ].join('\n'),
  });
}

test('two unused names from one export list apply together in one run', (context) => {
  for (const [exportLine, expected] of [
    ['export { first, second, keep };', 'export { keep };'],
    ['export { keep, first, second };', 'export { keep };'],
    ['export { first, keep, second };', 'export { keep };'],
  ]) {
    const directory = project(context, exportLine, 'keep');
    const ids = unusedExportIds(directory, ['first', 'second']);
    const result = run(directory, 'maint', '.', '--fix', '--only', ids.join(','), '--json');
    assert.equal(result.status, 0, result.stdout + result.stderr);
    const report: { applied: string[]; failed: unknown[] } = JSON.parse(result.stdout);
    assert.deepEqual(report.failed, [], exportLine);
    const helpers = fs.readFileSync(path.join(directory, 'src', 'helpers.mjs'), 'utf8');
    assert.equal(helpers.split('\n')[3], expected, exportLine);
  }
});

function exportLine(directory: string): string {
  return fs.readFileSync(path.join(directory, 'src', 'helpers.mjs'), 'utf8').split('\n')[3];
}

test('choosing one unused name from an export list removes only that name', (context) => {
  for (const command of [
    ['maint', '.', '--fix', '--only'],
    ['fix', '--only', 'maint', '--id'],
  ]) {
    const directory = project(context, 'export { first, second, keep };', 'keep');
    const [first] = unusedExportIds(directory, ['first', 'second']);
    const result = run(directory, ...command, first, '--json');
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.equal(exportLine(directory), 'export { second, keep };', command.join(' '));
  }
});

test('loadwise fix --id with every unused name of an export list removes them in one edit', (context) => {
  const directory = project(context, 'export { first, second, keep };', 'keep');
  const ids = unusedExportIds(directory, ['first', 'second']);
  const result = run(directory, 'fix', '--only', 'maint', '--id', ids.join(','), '--json');
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.equal(exportLine(directory), 'export { keep };');
});

test('choosing every name preserves an empty export marker', (context) => {
  for (const [command, original] of [
    [['maint', '.', '--fix', '--only'], 'export { first, second };'],
    [['fix', '--only', 'maint', '--id'], 'export { first, second, };'],
  ] as const) {
    const directory = project(context, original);
    const ids = unusedExportIds(directory, ['first', 'second']);
    const result = run(directory, ...command, ids.join(','), '--json');
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.match(exportLine(directory), /^export \{\s*\};$/);
  }
});

test('choosing every name leaves valid syntax when the trailing comma is on the next line', (context) => {
  const directory = project(context, 'export { first, second\n, };');
  const ids = unusedExportIds(directory, ['first', 'second']);
  run(directory, 'maint', '.', '--fix', '--only', ids.join(','), '--no-format', '--json');

  const helpers = path.join(directory, 'src', 'helpers.mjs');
  const parsed = spawnSync(process.execPath, ['--check', helpers], { encoding: 'utf8', windowsHide: true });
  assert.equal(parsed.status, 0, parsed.stderr);
  assert.match(fs.readFileSync(helpers, 'utf8'), /export\s*\{/);
});

test('full-list grouping requires the closing brace on the edited line', () => {
  const line = 'export { first, second';
  const spans: [number, number][] = [
    [line.indexOf('first'), line.indexOf('first') + 'first'.length],
    [line.indexOf('second'), line.indexOf('second') + 'second'.length],
  ];
  assert.equal(withoutListEntries(line, spans, new Set([0, 1])), undefined);
  assert.equal(withoutListEntries(line + ',', spans, new Set([0, 1])), undefined);
});

test('choosing a subset keeps the remaining name when the trailing comma is on the next line', (context) => {
  const directory = project(context, 'export { first, second, keep\n, };', 'keep');
  const ids = unusedExportIds(directory, ['first', 'second']);
  const result = run(directory, 'maint', '.', '--fix', '--only', ids.join(','), '--no-format', '--json');
  assert.equal(result.status, 0, result.stdout + result.stderr);
  assert.equal(exportLine(directory), 'export { keep');
});

test('unified prompts combine only individually approved removals from one export list', (context) => {
  const original = 'export { first, second, keep };';
  const directory = project(context, original, 'keep');
  const args = ['fix', '--only', 'maint', '--rule', 'unused-export', '--no-format'];
  const bulk = run(directory, ...args, '--all', '--json');
  assert.equal(bulk.status, 0, bulk.stderr);
  assert.equal(JSON.parse(bulk.stdout).pendingReview.length, 2);
  assert.equal(exportLine(directory), original);
  const terminal = path.join(directory, 'tty.cjs');
  fs.writeFileSync(terminal, "Object.defineProperty(process.stdin, 'isTTY', { value: true });");
  for (const [input, expected] of [
    ['y\nn\n', 'export { second, keep };'],
    ['y\ny\n', 'export { keep };'],
  ]) {
    const result = spawnSync(process.execPath, ['--require', terminal, cli, ...args, '--interactive'], {
      cwd: directory,
      encoding: 'utf8',
      input,
      windowsHide: true,
    });
    assert.equal(result.status, 0, result.stdout + result.stderr);
    assert.equal(exportLine(directory), expected);
    const helpers = path.join(directory, 'src', 'helpers.mjs');
    fs.writeFileSync(helpers, fs.readFileSync(helpers, 'utf8').replace(expected, original));
  }
});

for (const [secondAnswer, expected] of [
  ['n', 'export { second, keep };'],
  ['y', 'export { keep };'],
]) {
  test('maint --fix combines approved export removals with second answer ' + secondAnswer, async (context) => {
    const directory = project(context, 'export { first, second, keep };', 'keep');
    const simulateTerminal = path.join(directory, 'tty.cjs');
    fs.writeFileSync(simulateTerminal, "Object.defineProperty(process.stdin, 'isTTY', { value: true });");
    const child = spawn(process.execPath, ['--require', simulateTerminal, cli, 'maint', '.', '--fix', '--no-format'], {
      cwd: directory,
    });
    context.after(() => child.kill());
    const answers = ['y', secondAnswer];
    let output = '';
    child.stdout.setEncoding('utf8').on('data', (chunk: string) => {
      output += chunk;
      if (!output.includes('uit: ')) return;
      output = '';
      child.stdin.write(`${answers.shift() ?? 'q'}\n`);
    });
    await new Promise((resolve, reject) => {
      child.on('error', reject);
      child.on('close', resolve);
    });
    assert.deepEqual(answers, []);
    assert.equal(exportLine(directory), expected);
  });
}
