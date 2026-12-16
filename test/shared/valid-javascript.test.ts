import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { spawnSync } from 'node:child_process';
import ts from 'typescript';
import { maxComponentSourceBytes } from '../../lib/shared/system/component-source.js';
import { tempProject } from './temp-project.js';
import {
  locateDiagnostic,
  nativeSyntaxFailureMessage,
  remainingSyntaxFailures,
  syntaxFailureMessage,
} from '../../lib/shared/analysis/valid-javascript.js';

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const octalScript = "const banner = '\\033[1;92mpnpm\\033[0;31m';\nconsole.error(banner, 0777, 08);\n";
const closureJSDoc = [
  '/**',
  ' * @typedef {function(): Promise<object>} GetFreeTier',
  ' */',
  'module.exports = class Routing {',
  '  /** @typedef {URL} */',
  '  #siteUrl;',
  '};',
  '',
].join('\n');

function remainingCodes(filename: string, text: string): number[] {
  const source = ts.createSourceFile(filename, text, ts.ScriptTarget.Latest, true);
  return remainingSyntaxFailures(filename, source.parseDiagnostics ?? [], locateDiagnostic, text).map(
    ({ code }) => code,
  );
}

test('malformed bindings retain the compiler diagnostic and only suggest aliases for reserved names', () => {
  function reasons(text: string) {
    const source = ts.createSourceFile('sample.js', text, ts.ScriptTarget.Latest, true);
    return (source.parseDiagnostics ?? []).map((error) => syntaxFailureMessage(source, error));
  }
  const [reason] = reasons('request.then(({ return }) => {});');
  assert.match(reason, /TS1005.*reserved property name/);
  assert.deepEqual(reasons('request.then(({ return: result }) => use(result));'), []);
  assert.doesNotMatch(reasons('const { value: } = input;')[0], /reserved property name/);
  assert.doesNotMatch(reasons('const invalid = call());')[0], /reserved property name/);
});

test('a later reserved binding still gets an alias hint and an existing colon does not', () => {
  const text = 'const broken = ; const { return } = input; const { return: } = input;';
  const source = ts.createSourceFile('sample.ts', text, ts.ScriptTarget.Latest, true);
  const diagnostics = source.parseDiagnostics ?? [];
  assert.deepEqual(
    diagnostics.map(({ code }) => code),
    [1109, 1005, 1003],
  );
  for (const diagnostic of diagnostics.slice(1)) {
    const startPosition = source.getLineAndCharacterOfPosition(diagnostic.start ?? 0);
    const native = nativeSyntaxFailureMessage(source, { code: diagnostic.code, startPosition }, 'native');
    const bundled = syntaxFailureMessage(source, diagnostic);
    for (const reason of [native, bundled]) {
      assert.equal(reason.includes('reserved property name'), diagnostic.code === 1005, reason);
    }
  }
});

test('native syntax hints require the same diagnostic at the same position', () => {
  const text = 'function run() {';
  const source = ts.createSourceFile('fixture.ts', text, ts.ScriptTarget.Latest, true);
  const formatted = 'fixture.ts(1,17): error TS1005';
  const describe = (code: number, character: number) =>
    nativeSyntaxFailureMessage(source, { code, startPosition: { line: 0, character } }, formatted);
  assert.match(describe(1005, text.length), /TS1005.*opening delimiter at 1:16/);
  assert.equal(describe(1005, text.length + 1), formatted);
  assert.equal(describe(1128, text.length), formatted);
});

test('native syntax hints stop at the byte limit even for a shorter multibyte string', () => {
  const prefix = 'function run() { //';
  const text = prefix + 'é'.repeat(maxComponentSourceBytes / 2);
  const source = ts.createSourceFile('large.ts', text, ts.ScriptTarget.Latest, true);
  const diagnostic = { code: 1005, startPosition: { line: 0, character: text.length } };
  assert.equal(nativeSyntaxFailureMessage(source, diagnostic, 'native'), 'native');
});

test('legacy octal forms are valid in a sloppy-mode script and invalid in strict code', () => {
  assert.deepEqual(remainingCodes('/project/script.js', octalScript), []);
  assert.deepEqual(remainingCodes('/project/script.cjs', octalScript), []);
  assert.equal(remainingCodes('/project/module.mjs', octalScript).length, 4);
  assert.equal(remainingCodes('/project/module.js', `${octalScript}export {};\n`).length, 4);
  assert.equal(remainingCodes('/project/strict.js', `'use strict';\n${octalScript}`).length, 4);
  assert.equal(remainingCodes('/project/types.ts', octalScript).length, 4);
  const strictFunction = "function run() {\n  'use strict';\n  return '\\033';\n}\nconst loose = '\\033';\n";
  assert.deepEqual(remainingCodes('/project/function.js', strictFunction), [1487]);
  assert.deepEqual(remainingCodes('/project/class.js', "class Banner {\n  text = '\\033';\n}\n"), [1487]);
  // An octal escape in a template is an error in every mode.
  assert.deepEqual(remainingCodes('/project/template.js', 'const banner = `\\033`;\n'), [1487]);
});

test('a script in a "type": "module" package is strict', (context) => {
  const directory = tempProject(context, { 'package.json': '{ "type": "module" }\n', 'script.js': octalScript });
  assert.equal(remainingCodes(path.join(directory, 'script.js'), octalScript).length, 4);
  assert.deepEqual(remainingCodes(path.join(directory, 'script.cjs'), octalScript), []);
});

test('only diagnostics inside a JavaScript comment are dropped', () => {
  const text = '/** @type {function(} */\nconst value = 1;\nrun(value;\n';
  const comment = { code: 1003, position: text.indexOf('(') };
  const code = { code: 1005, position: text.indexOf(';\n', text.indexOf('run')) };
  const located = (failure: typeof comment) => failure;
  assert.deepEqual(remainingSyntaxFailures('/project/file.js', [comment, code], located, text), [code]);
  assert.deepEqual(remainingSyntaxFailures('/project/file.ts', [comment, code], located, text), [comment, code]);
  const byLine = { code: 1003, position: { line: 0, character: 19 } };
  assert.deepEqual(
    remainingSyntaxFailures('/project/file.js', [byLine], (failure) => failure, text),
    [],
  );
});

test('checkers scan valid JavaScript that strict parsing or a Closure JSDoc type used to skip', (context) => {
  const directory = tempProject(context, {
    'package.json': '{ "private": true, "type": "commonjs" }\n',
    'jsconfig.json': JSON.stringify({ compilerOptions: { checkJs: false, module: 'nodenext', strict: true } }),
    'banner.js': octalScript,
    'routing.js': closureJSDoc,
    'broken.mjs': "export const banner = '\\033';\n",
    'binding.mjs': 'request.then(({ return }) => {});',
  });
  const checks = [['perf', '--engine', 'js'], ['perf', '--engine', 'native'], ['rel'], ['maint']];
  for (const args of checks) {
    const result = spawnSync(process.execPath, [bin, ...args, '--json'], {
      cwd: directory,
      encoding: 'utf8',
      env: { ...process.env, LOADWISE_AGENT: '0' },
      timeout: 120000,
    });
    const label = args.join(' ');
    assert.equal(result.status, 2, `${label}: ${result.stderr}`);
    const report: { skippedFiles?: { file: string; reason: string }[] } = JSON.parse(result.stdout);
    assert.deepEqual(
      report.skippedFiles?.map(({ file }) => path.basename(file)).sort(),
      ['binding.mjs', 'broken.mjs'],
      `${label}: ${result.stderr}`,
    );
    const binding = report.skippedFiles?.find(({ file }) => path.basename(file) === 'binding.mjs');
    assert.match(binding?.reason ?? '', /TS1005.*reserved property name/, label);
  }
});
