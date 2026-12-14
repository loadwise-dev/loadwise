import assert from 'node:assert/strict';
import test from 'node:test';
import { analyzeFile } from '../../lib/reliability/analyze.js';
import { withProgram } from '../performance/helpers.js';

test('a lossy text rewrite requires an external string path and a proven synchronous UTF-8 round trip', () => {
  const source = [
    "import { readFileSync as read, writeFileSync as write } from 'node:fs';",
    'export function edit(file: string, other: string, descriptor: number) {',
    '  const original = file;',
    '  const bytes = read(original);',
    "  const changed = bytes.toString('utf-8').replace('old', 'new');",
    "  write(file, changed, 'utf8');",
    "  write(file, read(file, 'utf8').replaceAll('old', 'new'));",
    '  write(other, changed);',
    "  write(file, new TextDecoder('utf-8', { fatal: true, ignoreBOM: true }).decode(bytes).replace('old', 'new'));",
    "  write(file, bytes.toString('latin1').replace('old', 'new'));",
    "  write(file, changed, 'base64');",
    "  write(descriptor, read(descriptor, 'utf8').replace('old', 'new'));",
    "  void read(file, 'utf8').replace('old', 'new');",
    '}',
    "export function fixed(file: 'README.md') { write(file, read(file, 'utf8').replace('old', 'new')); }",
    "export function owned() { write('owned.txt', read('owned.txt', 'utf8').replace('old','new')); }",
    "function privateEdit(file: string) { write(file, read(file, 'utf8').replace('old', 'new')); }",
    "export function reassigned(file: string) { const text = read(file, 'utf8'); file = 'fixed'; write(file, text.replace('old','new')); }",
    "export function custom(file: string, fs: any) { fs.writeFileSync(file, fs.readFileSync(file, 'utf8').replace('old', 'new')); }",
  ].join('\n');
  const results = withProgram(source, {}, analyzeFile).filter(
    ({ ruleId }) => ruleId === 'lossy-same-file-text-rewrite',
  );
  assert.deepEqual(
    results.map(({ line }) => line),
    [6, 7],
  );
  assert.ok(results.every(({ contextualReason, fix }) => contextualReason?.includes('guarantee valid UTF-8') && !fix));
});

test('caller paths require stable working-directory evidence between the read and the write', () => {
  const read = "const text = readFileSync(file, 'utf8');";
  const write = "writeFileSync(file, text.replace('old', 'new'));";
  const change = "process.chdir('elsewhere');";
  const operations = [
    [read, change, write],
    [read, "move('elsewhere');", write],
    [read, 'moveWorkspace();', write],
    [change, read, write],
    [read, write, change],
    [read, "lookalike.chdir('elsewhere');", write],
    [read, `for (const item of entries) { ${write} ${change} }`],
    [`for (const item of entries) { ${read} ${write} ${change} }`],
  ];
  const source = [
    "import { readFileSync, writeFileSync } from 'node:fs';",
    "import { chdir as move } from 'node:process';",
    "function moveWorkspace() { process.chdir('elsewhere'); }",
    ...operations.map(
      (parts, index) =>
        `export function edit${index}(file: string, lookalike: { chdir(path: string): void }) { ${parts.join(' ')} }`,
    ),
  ].join('\n');
  const findings = withProgram(source, {}, analyzeFile).filter(
    ({ ruleId }) => ruleId === 'lossy-same-file-text-rewrite',
  );
  assert.deepEqual(
    findings.map(({ line }) => line),
    [7, 8, 9, 11],
  );
  assert.ok(findings.every(({ contextualReason, fix }) => contextualReason && !fix));
});

test('nested and recursive helper calls propagate working-directory changes to the rewrite', () => {
  for (const [operation, expected] of [
    ["process.chdir('other')", 0],
    ['void 0', 1],
  ] as const) {
    const source = [
      "import {readFileSync, writeFileSync} from 'node:fs';",
      `function move() { ${operation}; }`,
      'function first(repeat: boolean) { if (repeat) second(false); else move(); }',
      'function second(repeat: boolean) { first(repeat); }',
      "export function edit(file:string) { const text=readFileSync(file,'utf8'); second(true); writeFileSync(file,text.replace('a','b')); }",
    ].join('\n');
    const findings = withProgram(source, {}, analyzeFile).filter(
      ({ ruleId }) => ruleId === 'lossy-same-file-text-rewrite',
    );
    assert.equal(findings.length, expected);
  }
});

test('local instance method calls propagate working-directory changes to the rewrite', () => {
  for (const [operation, expected] of [
    ["process.chdir('/output')", 0],
    ['void 0', 1],
  ] as const) {
    const source = [
      "import { readFileSync, writeFileSync } from 'node:fs';",
      `class OutputDirectory { enter() { ${operation}; } }`,
      'const outputDirectory = new OutputDirectory();',
      "export function rewrite(filename: string) { const text = readFileSync(filename, 'utf8'); outputDirectory.enter(); writeFileSync(filename, text.replace('old', 'new')); }",
    ].join('\n');
    const findings = withProgram(source, {}, analyzeFile).filter(
      ({ ruleId }) => ruleId === 'lossy-same-file-text-rewrite',
    );
    assert.equal(findings.length, expected);
  }
});

test('permissive UTF-8 replacement can change untouched bytes, while a fatal decoder rejects them', () => {
  const input = Buffer.from([0xe9, 0x20, 0x61]);
  assert.deepEqual([...Buffer.from(input.toString('utf8').replace('a', 'b'))], [0xef, 0xbf, 0xbd, 0x20, 0x62]);
  const decoder = new TextDecoder('utf-8', { fatal: true, ignoreBOM: true });
  assert.throws(() => decoder.decode(input), TypeError);
  const valid = Buffer.from('\uFEFFcafé a');
  assert.deepEqual(Buffer.from(decoder.decode(valid).replace(' a', ' b')), Buffer.from('\uFEFFcafé b'));
});
