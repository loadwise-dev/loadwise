import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import { reliabilityAnalyzers } from '../../lib/performance/projects.js';
import { buildFix, createFileCache } from '../../lib/performance/site-fix.js';
import { applyBulkFixes } from '../../lib/shared/fix.js';
import { checkCrlfLineSplit } from '../../lib/reliability/crlf-line-split.js';
import { withProgram } from '../performance/helpers.js';
import { requireOnlyChange, scanWithFixes } from '../performance/site-fix-helpers.js';

const ruleId = 'crlf-unsafe-line-split';

test('the CRLF review preview replaces only the proven literal delimiter', (context) => {
  const source = [
    "import { readFileSync } from 'node:fs';",
    "const separator = '\\n';",
    "const lines = readFileSync('a.txt', 'utf8').split(/* delimiter */ '\\n', 2);",
    "export const marker = lines.includes('ready');",
    "export const unrelated = 'other'.split('\\n');",
    "export const dynamic = readFileSync('b.txt', 'utf8').split(separator).includes('ready');",
    '',
  ].join('\n');
  const { root, findings } = scanWithFixes(context, { 'read.ts': source }, { analyzers: reliabilityAnalyzers });
  const splits = findings.filter((finding) => finding.ruleId === ruleId);
  assert.deepEqual(
    splits.map(({ line, column }) => [line, column]),
    [
      [3, 15],
      [6, 24],
    ],
  );
  const [literal, dynamic] = splits;
  assert.equal(literal.fix?.requiresReview, true);
  assert.equal(dynamic.fix, undefined);
  assert.match(requireOnlyChange(literal).after, /split\(\/\* delimiter \*\/ \/\\r\?\\n\/, 2\)/);
  // The scan reports paths from the working directory; the fix run resolves them from the project.
  const fix = literal.fix;
  assert.ok(fix);
  const changes = fix.changes.map((change) => ({ ...change, file: path.relative(root, path.resolve(change.file)) }));
  const preview = applyBulkFixes([{ ...literal, fix: { ...fix, changes } }], root, {
    verifyTypes: false,
    dryRun: true,
    includeReview: true,
  });
  const expected = source.replace("/* delimiter */ '\\n'", '/* delimiter */ /\\r?\\n/');
  assert.equal(preview.updates[0]?.after, expected);
  assert.equal(fs.readFileSync(path.join(root, 'read.ts'), 'utf8'), source);
  const remaining = withProgram(expected, {}, (program, file) =>
    checkCrlfLineSplit(file, 'read.ts', program.getTypeChecker()),
  );
  assert.deepEqual(
    remaining.map(({ line }) => line),
    [6],
  );
  assert.deepEqual('ready\r\nnext\r\n'.split(/\r?\n/, 2), 'ready\nnext\n'.split('\n', 2));
});

test('the CRLF review preview is not offered when the split lines are joined again', (context) => {
  const source = [
    "import fs from 'node:fs';",
    'export function addEntry(file: string, entry: string) {',
    "  const lines = fs.readFileSync(file, 'utf8').split('\\n');",
    "  const at = lines.indexOf('## [Unreleased]');",
    '  lines.splice(at + 1, 0, entry);',
    "  fs.writeFileSync(file, lines.join('\\n'));",
    '}',
    'export function viaAlias(file: string) {',
    "  const rows = fs.readFileSync(file, 'utf8').split('\\n');",
    '  const copy = rows;',
    "  return rows.includes('ready') && [...copy.slice(1)].join('\\n');",
    '}',
    'export function viaBracket(file: string) {',
    "  const parts = fs.readFileSync(file, 'utf8').split('\\n');",
    "  return parts.includes('ready') && parts['join']('\\n');",
    '}',
    '',
  ].join('\n');
  const { findings } = scanWithFixes(context, { 'update.ts': source }, { analyzers: reliabilityAnalyzers });
  const splits = findings.filter((finding) => finding.ruleId === ruleId);
  assert.deepEqual(
    splits.map(({ line, fix }) => [line, fix]),
    [
      [3, undefined],
      [9, undefined],
      [14, undefined],
    ],
  );
});

test('the CRLF review checks joins in scope, including assignments to aliases', (context) => {
  const source = [
    "import fs from 'node:fs';",
    'export function read(file: string) {',
    "  const lines = fs.readFileSync(file, 'utf8').split('\\n');",
    "  return lines.includes('ready');",
    '}',
    "export function render(lines: string[]) { return lines.join('\\n'); }",
    'export function copy(file: string) {',
    "  const rows = fs.readFileSync(file, 'utf8').split('\\n');",
    '  let copy: string[]; copy = rows;',
    "  return rows.includes('ready') && copy.join('\\n');",
    '}',
  ].join('\n');
  const { findings } = scanWithFixes(context, { 'read.ts': source }, { analyzers: reliabilityAnalyzers });
  const splits = findings.filter((finding) => finding.ruleId === ruleId);
  assert.deepEqual(
    splits.map(({ line, fix }) => [line, fix?.requiresReview]),
    [
      [3, true],
      [8, undefined],
    ],
  );
});

test('the CRLF review builder declines a direct assignment that is joined later', (context) => {
  const source = "let lines: string[];\nlines = input.split('\\n');\nlines.join('\\n');\n";
  const { root } = scanWithFixes(context, { 'read.ts': source });
  const finding = { file: path.join(root, 'read.ts'), ruleId, line: 2, column: 9, message: 'Fixture' };
  assert.equal(buildFix(finding, createFileCache()), undefined);
  fs.writeFileSync(finding.file, source.replace('lines.join', 'lines.includes'));
  assert.equal(buildFix(finding, createFileCache())?.requiresReview, true);
});

test('the CRLF review declines lines passed to a sibling function for rejoining', (context) => {
  const source = [
    "import fs from 'node:fs';",
    "function render(lines: string[]) { return lines.join('\\n'); }",
    'export function read(file: string) {',
    "  const lines = fs.readFileSync(file, 'utf8').split('\\n');",
    "  return lines.includes('ready') && render(lines);",
    '}',
  ].join('\n');
  const { findings } = scanWithFixes(context, { 'read.ts': source }, { analyzers: reliabilityAnalyzers });
  const splits = findings.filter((finding) => finding.ruleId === ruleId);
  assert.deepEqual(
    splits.map(({ line, fix }) => [line, fix]),
    [[4, undefined]],
  );
});

test('the CRLF review declines a helper that can dispatch to a custom split method', (context) => {
  const source = [
    "import fs from 'node:fs';",
    'type Custom = { split(separator: string): string[] };',
    'export function read(input: string | Custom) {',
    "  return input.split('\\n').includes('ready');",
    '}',
    "read(fs.readFileSync('file.txt', 'utf8'));",
    'read({ split: separator => [separator.toUpperCase()] });',
  ].join('\n');
  for (const input of [source, source.replace('string | Custom', 'any')]) {
    const { findings } = scanWithFixes(context, { 'read.ts': input }, { analyzers: reliabilityAnalyzers });
    const splits = findings.filter((finding) => finding.ruleId === ruleId);
    assert.deepEqual(
      splits.map(({ line, fix }) => [line, fix]),
      [[4, undefined]],
    );
  }
});

test('the CRLF review builder declines same-position split calls', (context) => {
  const { root } = scanWithFixes(context, {
    'read.ts': "declare const input: { split(value: string): string };\ninput.split('\\n').split('\\n');\n",
  });
  assert.equal(
    buildFix({ file: path.join(root, 'read.ts'), ruleId, line: 2, column: 1, message: 'Fixture' }, createFileCache()),
    undefined,
  );
});
