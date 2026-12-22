import fs from 'node:fs';
import path from 'node:path';
import { spawnSync } from 'node:child_process';
import assert from 'node:assert/strict';
import test from 'node:test';
import { tempDirectory } from '../shared/temp-project.js';
import type { TestContext } from 'node:test';
import { parseReport } from '../types/cli-report.js';
import { relatedOf } from '../types/finding-related.js';
import type { FileMap } from '../types/project-files.js';
const cli = path.join(import.meta.dirname, '../../bin/loadwise.js');

// Under the 3,000 nesting levels past which Loadwise skips a file.
const wideOperandCount = 2500;
// Within the duplicate detector's 8192-node body cap, so the long chain is still canonicalized.
const duplicateOperandCount = 2500;

function workspace(context: TestContext, files: FileMap) {
  const directory = tempDirectory(context, 'maintainability-deep-');
  for (const [name, content] of Object.entries(files)) fs.writeFileSync(path.join(directory, name), content);
  return directory;
}

function operandChain(count: number) {
  return Array.from({ length: count }, (_, index) => `a${index}`).join(' + ');
}

function longSum(name: string) {
  return [
    `export function ${name}(a0, rest) {`,
    `  const total = ${operandChain(duplicateOperandCount)};`,
    '  const scaled = total * 2;',
    '  return scaled + rest;',
    '}',
  ].join('\n');
}

const deepControlFlow = [
  "import { helper } from './helper';",
  'export function route(items) {',
  '  for (const item of items) {',
  '    if (item.active) {',
  '      while (item.pending) {',
  '        if (item.ready) {',
  '          if (item.urgent) return helper(item);',
  '        }',
  '        item.pending--;',
  '      }',
  '    }',
  '  }',
  '}',
].join('\n');

function stringChain(count: number) {
  return Array.from({ length: count }, (_, index) => `'p${index}'`).join(' + ');
}

test('deeply chained expressions inside function bodies scan without exhausting the call stack', (context) => {
  const directory = workspace(context, {
    'helper.ts': 'export function helper(value: string) {\n  return value;\n}\n',
    'wide.ts': [
      "import { helper } from './helper';",
      'export function build() {',
      `  const text = ${stringChain(wideOperandCount)};`,
      '  return helper(text);',
      '}',
    ].join('\n'),
    'server.ts': [
      "import http from 'node:http';",
      'export function render() {',
      `  const text = ${stringChain(wideOperandCount)};`,
      '  console.log(text);',
      '}',
      'http.createServer(() => render()).listen(3000);',
    ].join('\n'),
    'load.ts': [
      'export async function load(fetcher: () => Promise<string>) {',
      `  return fetcher().then((value) => value + ${stringChain(wideOperandCount)});`,
      '}',
    ].join('\n'),
  });
  const result = spawnSync(process.execPath, [cli, 'maint', directory, '--json'], { encoding: 'utf8' });
  assert.equal(result.status, 0, result.stderr);
  const report = parseReport(result.stdout);
  assert.equal(report.scannedFiles, 4);
  assert.deepEqual(
    report.findings.filter(({ ruleId }) => ruleId === 'stray-console').map(({ file, line }) => ({ file, line })),
    [{ file: 'server.ts', line: 4 }],
  );
});

test('deeply chained expressions scan without exhausting the call stack', (context) => {
  const directory = workspace(context, {
    'helper.ts': 'export function helper(value) { return value; }\n',
    'wide.ts': [
      "import { helper } from './helper';",
      `export const x = helper(${operandChain(wideOperandCount)});`,
      `export const lazy = () => require('./helper') && ${operandChain(wideOperandCount)};`,
    ].join('\n'),
    'sums.ts': [longSum('first'), longSum('second')].join('\n'),
    'deep.ts': deepControlFlow,
  });
  const result = spawnSync(process.execPath, [cli, 'maint', directory, '--json', '--include-contextual'], {
    encoding: 'utf8',
  });
  assert.equal(result.status, 0, result.stderr);
  const report = parseReport(result.stdout);
  assert.equal(report.scannedFiles, 4);
  assert.equal(report.resolvedInternalEdges, 3);
  assert.deepEqual(
    report.findings.map(({ file, line, ruleId }) => ({ file, line, ruleId })),
    [
      { file: 'deep.ts', line: 7, ruleId: 'deep-control-flow' },
      { file: 'sums.ts', line: 1, ruleId: 'duplicate-implementation' },
    ],
  );
  assert.deepEqual(
    relatedOf(report.findings[1]).map(({ file, line }) => ({ file, line })),
    [{ file: 'sums.ts', line: 6 }],
  );
});

test('a file nested past 3,000 levels is skipped and reported instead of crashing the scan', (context) => {
  const directory = workspace(context, {
    'ok.ts': 'export const port = 3000;\n',
    'wide.ts': `export const x = ${operandChain(5000)};\n`,
  });
  const result = spawnSync(process.execPath, [cli, 'maint', directory, '--json'], { encoding: 'utf8' });
  assert.equal(result.status, 2, result.stderr);
  assert.match(result.stderr, /wide\.ts:1:1 The code is nested more than 3000 levels deep/);
});
