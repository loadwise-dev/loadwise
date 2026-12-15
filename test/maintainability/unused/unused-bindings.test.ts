import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { spawn, spawnSync } from 'node:child_process';
import test from 'node:test';
import { tempDirectory } from '../../shared/temp-project.js';
import type { TestContext } from 'node:test';
import ts from 'typescript';
import { checkUnusedBindings } from '../../../lib/maintainability/unused/unused-bindings.js';
import { attachSiteFixes, buildFix } from '../../../lib/maintainability/cli/site-fix.js';
import { combineImportRemovals } from '../../../lib/maintainability/site-fixes/unused-bindings.js';
import { applyFix } from '../../../lib/maintainability/cli/apply-fix.js';
import type { Finding } from '../../../lib/shared/types.js';

const cli = path.join(import.meta.dirname, '../../../bin/loadwise.js');

function scan(text: string, file = 'sample.ts', options: ts.CompilerOptions = {}) {
  const sourceFile = ts.createSourceFile(file, text, ts.ScriptTarget.Latest, true);
  return { sourceFile, findings: checkUnusedBindings(sourceFile, file, options) };
}

function names(text: string, file?: string, options?: ts.CompilerOptions): string[] {
  return scan(text, file, options).findings.map((finding) => finding.ruleId + ':' + finding.message.split("'")[1]);
}

test('unrelated property names do not keep a local function alive', () => {
  const source = 'function stale() {}\nexport const value = obj.stale();';
  assert.deepEqual(names(source), ['unused-local-function:stale']);
  assert.deepEqual(names(source + '\nexport const api = { stale };'), []);
});

function fixed(text: string, ruleId: string, file = 'sample.ts') {
  const { sourceFile, findings } = scan(text, file);
  const entry = {
    text,
    sourceFile,
    absolute: file,
    filename: file,
    lineStarts: [...sourceFile.getLineStarts()],
    scriptKind: sourceFile.scriptKind,
  };
  const fixes = findings
    .filter((finding: Finding) => finding.ruleId === ruleId)
    .map((finding) => buildFix(finding, () => entry, { comments: false }));
  return fixes.map((fix) => {
    if (!fix) return undefined;
    let after = text;
    applyFix(fix, { readFile: () => text, writeFile: (_file, value) => (after = value) });
    return { after, requiresReview: Boolean(fix.requiresReview) };
  });
}

test('reports each unused default, named and namespace import once', () => {
  const text = "import a, { b, c as d } from 'x';\nimport * as ns from 'y';\nimport type { T } from 'z';\n";
  assert.deepEqual(names(text), [
    'unused-import:a',
    'unused-import:b',
    'unused-import:d',
    'unused-import:ns',
    'unused-import:T',
  ]);
});

test('references of every kind count as uses', () => {
  const text = [
    "import { a, b, c, d, e, f } from 'x';",
    'type Alias = typeof a;',
    'export { b };',
    '@c() class K { m(): d { return 1; } }',
    'const el = <e.Tag />;',
    'f(1);',
    'export { Alias, K, el };',
  ].join('\n');
  assert.deepEqual(names(text, 'sample.tsx'), []);
});

test('keeps side-effect imports, declaration files and noUnusedLocals projects', () => {
  assert.deepEqual(names("import './polyfill';\n"), []);
  assert.deepEqual(names("import { a } from 'x';\n", 'types.d.ts'), []);
  assert.deepEqual(
    names("import { a } from 'x';\nconst b = 1;\nexport function f() { const c = 2; }\n", 'sample.ts', {
      noUnusedLocals: true,
    }),
    [],
  );
});

test('the classic JSX factory import is used by JSX, an automatic runtime import is not', () => {
  const text = "import React from 'react';\nexport const el = <div />;\n";
  assert.deepEqual(names(text, 'view.tsx', { jsx: ts.JsxEmit.React }), []);
  assert.deepEqual(names(text, 'view.tsx', {}), []);
  assert.deepEqual(names(text, 'view.tsx', { jsx: ts.JsxEmit.ReactJSX }), ['unused-import:React']);
  assert.deepEqual(names("import React from 'react';\nexport const n = 1;\n", 'view.tsx', { jsx: ts.JsxEmit.React }), [
    'unused-import:React',
  ]);
});

test('a name used only in JSDoc is kept', () => {
  assert.deepEqual(names("import { Foo } from 'x';\n/** @type {Foo} */\nexport const v = null;\n", 'a.js'), []);
});

test('reports unused locals but not underscore, rest siblings, loop variables or catch bindings', () => {
  const text = [
    'export function run(items: number[]) {',
    '  const unused = 1;',
    '  const _ignored = 2;',
    '  const { omitted, ...rest } = { omitted: 1, other: 2 };',
    '  for (const item of items) {}',
    '  try { rest.other; } catch (error) {}',
    '  let assigned = 0;',
    '  assigned = 1;',
    '  return rest;',
    '}',
  ].join('\n');
  assert.deepEqual(names(text), ['unused-local-variable:unused']);
});

test('an import hidden by a parameter or local of the same name is unused', () => {
  const text = [
    "import { format, inspect, join, stamp, Tag } from 'x';",
    'export function a(format: string) { return format.trim(); }',
    'export function b(items: string[]) { const inspect = items.length; return inspect; }',
    'export function c(row: { join(): string }) { return row.join(); }',
    'export function d() { try { return 1; } catch (stamp) { return stamp; } }',
    'export function e(Tag: string): Tag { return Tag; }',
  ].join('\n');
  assert.deepEqual(names(text), [
    'unused-import:format',
    'unused-import:inspect',
    'unused-import:join',
    'unused-import:stamp',
  ]);
});

test('a var in a nested block hides the import from its whole function body', () => {
  const text = [
    "import { format, inspect } from 'x';",
    'export function a(flag: boolean) { if (flag) { var format = 1; } return format; }',
    'export function b(list: number[]) { for (var inspect of list) void inspect; return inspect; }',
  ].join('\n');
  assert.deepEqual(
    scan(text).findings.map((finding) => [finding.ruleId, finding.line, finding.column]),
    [
      ['unused-import', 1, 10],
      ['unused-import', 1, 18],
    ],
  );
});

test('a var stays inside its own function, and a block let inside its block', () => {
  const text = [
    "import { format, inspect, join, stamp } from 'x';",
    'export function a() {',
    '  function inner() { if (format) { var format = 1; } return format; }',
    '  return format(inner());',
    '}',
    // Parameter initializers run before the body's `var` exists, so they read the import.
    'export function b(value = inspect()) { if (value) { var inspect = 1; } return inspect; }',
    'export function c(flag: boolean) { if (flag) { let join = 1; void join; } return join(); }',
    'export function d() { const run = () => { var stamp = 1; return stamp; }; return stamp(run()); }',
  ].join('\n');
  assert.deepEqual(names(text), []);
});

test('a JSX attribute name is not a read of the import with the same name', () => {
  const text = ["import { label } from 'x';", 'export const view = <input label="name" />;'].join('\n');
  assert.deepEqual(names(text, 'view.tsx', { jsx: ts.JsxEmit.ReactJSX }), ['unused-import:label']);
  const read = ["import { label } from 'x';", 'export const view = <input label={label} />;'].join('\n');
  assert.deepEqual(names(read, 'view.tsx', { jsx: ts.JsxEmit.ReactJSX }), []);
});

test('an import read anywhere outside its shadowing scope stays used', () => {
  const text = [
    "import { format, inspect, join } from 'x';",
    'export function a(format: string) { return format; }',
    'export const b = format(1);',
    'export function c(list: unknown[]) { for (const inspect of list) void inspect; return inspect(list); }',
    'export const d = { join };',
  ].join('\n');
  assert.deepEqual(names(text), []);
});

test('decorators and computed member names read the import despite a same-named parameter', () => {
  const text = [
    "import { Guard, Inject, key, token } from 'x';",
    'export class A {',
    '  @Guard() run(Guard: string) { return Guard; }',
    '  [key](key: number) { return key; }',
    '  build(@Inject(token) first: string, token: string) { return first + token; }',
    '}',
  ].join('\n');
  assert.deepEqual(names(text), []);
  const hidden = ["import { key } from 'x';", 'export class B { run(key: string) { return { [key]: 1 }; } }'].join(
    '\n',
  );
  assert.deepEqual(names(hidden), ['unused-import:key']);
});

test('a local named only in property positions is unused', () => {
  const text = [
    'export function summarize(order: { total: number }) {',
    '  const total = 0;',
    '  const subtotal = 1;',
    '  return { total: order.total, subtotal };',
    '}',
  ].join('\n');
  assert.deepEqual(names(text), ['unused-local-variable:total']);
  const [result] = fixed(text, 'unused-local-variable');
  assert.equal(result?.after, text.replace('  const total = 0;\n', ''));
});

test('lint directives only apply in comments and use the full list of rules', () => {
  const source = [
    'export const literal = "/* eslint-disable */";',
    'export const template = `// eslint-disable-next-line no-unused-vars`;',
    'const first = 1;',
    '/* eslint-disable',
    '   no-console */',
    'const second = 2;',
    '/* eslint-disable-next-line',
    '   no-console, no-unused-vars */',
    'const hidden = 3;',
    'const last = 4;',
  ].join('\n');
  assert.deepEqual(names(source), [
    'unused-local-variable:first',
    'unused-local-variable:second',
    'unused-local-variable:last',
  ]);
});

test('honours eslint-disable comments for unused variables', () => {
  const body = "import { a } from './a.js';\nconst b = 1;\n";
  for (const directive of [
    '/* eslint-disable */',
    '/* eslint-disable no-unused-vars */',
    '/* eslint-disable @typescript-eslint/no-unused-vars, no-console */',
  ]) {
    assert.deepEqual(names(`${directive}\n${body}export {};\n`), [], directive);
  }
  assert.deepEqual(names(`/* eslint-disable no-console */\n${body}`), ['unused-import:a', 'unused-local-variable:b']);
  const nextLine =
    "// eslint-disable-next-line @typescript-eslint/no-unused-vars\nimport { a } from './a.js';\nconst b = 1;\n";
  assert.deepEqual(names(nextLine), ['unused-local-variable:b']);
  assert.deepEqual(names('const b = 1; // eslint-disable-line no-unused-vars\nexport {};\n'), []);
});

test('skips fixtures, vendored files and documentation samples', () => {
  const text = "import { a } from './a.js';\nconst b = 1;\n";
  for (const file of [
    'src/rule.input.ts',
    'src/rule.output.ts',
    'test/__fixtures__/a.ts',
    'test/fixtures/a.ts',
    'test/__testfixtures__/a.ts',
    'vendor/a.ts',
    'public/assets/a.js',
    'docs/sample.ts',
    'examples/a.ts',
  ]) {
    assert.deepEqual(names(text, file), [], file);
  }
  assert.equal(names(text, 'src/real.ts').length, 2);
});

test('module-level private constants count, script globals and exports do not', () => {
  assert.deepEqual(names('const hidden = 1;\nexport const shown = 2;\n'), ['unused-local-variable:hidden']);
  assert.deepEqual(names('const global = 1;\n'), []);
});

test('explicit CommonJS files have private top-level bindings', () => {
  const text = 'const obsolete = 1;\nfunction stale() {}\nmodule.exports = {};';
  for (const file of ['entry.cjs', 'entry.cts']) {
    assert.deepEqual(names(text, file), ['unused-local-variable:obsolete', 'unused-local-function:stale']);
  }
});

test('generic parameters hide imported types without shadowing a value read', () => {
  const text = "import { Value } from './model';\nexport function copy<Value>(input: Value): Value { return input; }";
  assert.deepEqual(names(text), ['unused-import:Value']);
  assert.deepEqual(names(text + '\nexport type Original = typeof Value;'), []);
  assert.deepEqual(names(text + '\nexport type Original = Value;'), []);
});

test('only local names in specifiers and references outside labels read an import', () => {
  const source = [
    "import { source, output, loop, used } from './first';",
    "import { source as local } from './second';",
    'export { local as output, used as publicName };',
    'loop: while (true) { if (local) break loop; continue loop; }',
  ].join('\n');
  assert.deepEqual(names(source), ['unused-import:source', 'unused-import:output', 'unused-import:loop']);
});

test('automatic JSX still keeps explicit per-file factory imports', () => {
  const source = [
    '/* @jsx factory.h */',
    '/* @jsxFrag fragment */',
    "import React, { factory, fragment } from './jsx';",
    'export const view = <><div /></>;',
  ].join('\n');
  assert.deepEqual(names(source, 'view.tsx', { jsx: ts.JsxEmit.ReactJSX }), ['unused-import:React']);
});

test('a file with eval keeps its locals', () => {
  assert.deepEqual(names("export function f() { const x = 1; return eval('x'); }\n"), []);
});

test('removes one unused name and keeps the rest of the import', () => {
  const text = "import { a, b, c } from 'x';\nexport { a, c };\n";
  const [result] = fixed(text, 'unused-import');
  assert.equal(result?.after, "import { a, c } from 'x';\nexport { a, c };\n");
  const [defaultResult] = fixed("import d, { b } from 'x';\nexport { b };\n", 'unused-import');
  assert.equal(defaultResult?.after, "import { b } from 'x';\nexport { b };\n");
  const [namedResult] = fixed("import d, { b } from 'x';\nexport { d };\n", 'unused-import');
  assert.equal(namedResult?.after, "import d from 'x';\nexport { d };\n");
});

test('one import fix keeps unselected unused siblings', () => {
  const text = "import { one, two, used } from 'x';\nexport { used };\n";
  const [first, second] = fixed(text, 'unused-import');
  assert.equal(first?.after, text.replace('one, ', ''));
  assert.equal(second?.after, text.replace('two, ', ''));
});

test('scoped fixes merge only selected imports when other findings are present', (context) => {
  const root = tempDirectory(context, 'unused-import-scope-');
  const text = "import { first, second, third, used } from 'x';\nexport { used };\n";
  fs.writeFileSync(path.join(root, 'sample.ts'), text);
  const { findings } = scan(text);
  for (const [index, finding] of findings.entries()) finding.id = String(index);
  attachSiteFixes(findings, root, { comments: false, importSelection: new Set(['0', '2']) });
  const rewrites = findings.map((finding) => finding.fix?.changes[0].after);
  assert.deepEqual(rewrites, [
    "import { second, used } from 'x';",
    "import { first, third, used } from 'x';",
    "import { second, used } from 'x';",
  ]);
});

test('removing a whole import needs review unless it only held types', () => {
  const [value] = fixed("import { a } from 'x';\nexport const n = 1;\n", 'unused-import');
  assert.deepEqual(value, { after: 'export const n = 1;\n', requiresReview: true });
  const [typeOnly] = fixed("import type { T } from 'x';\nexport const n = 1;\n", 'unused-import');
  assert.deepEqual(typeOnly, { after: 'export const n = 1;\n', requiresReview: false });
});

test('interactive type import approvals preserve the boundary before a following expression', () => {
  const before = "import type { One, Two } from './types';";
  const source = 'rows()\n' + before + '\n[1].map(visit);';
  const changes = [before.replace('One, ', ''), before.replace(', Two', '')].map((after) => ({
    file: 'sample.ts',
    line: 2,
    before,
    after,
  }));
  combineImportRemovals(changes);
  for (const change of changes) {
    let rewritten = source;
    applyFix({ changes: [change] }, { readFile: () => source, writeFile: (_file, text) => (rewritten = text) });
    assert.equal(rewritten, 'rows()\n;\n[1].map(visit);');
  }
});

test('interactive import approvals cannot silently combine into a last-value removal', () => {
  for (const bindings of ['one, two', 'one, two, type Used']) {
    const before = `import { ${bindings} } from 'x';`;
    const changes = [before.replace('one, ', ''), before.replace(', two', '')].map((after) => ({
      file: 'index.ts',
      line: 1,
      before,
      after,
    }));
    const previews = structuredClone(changes);
    combineImportRemovals(changes);
    assert.deepEqual(changes, previews);
  }
});

test('interactive checker and unified fixes remove only approved import siblings', async (context) => {
  const root = tempDirectory(context, 'unused-import-approval-');
  fs.writeFileSync(path.join(root, 'package.json'), '{"type":"module","main":"index.ts"}');
  const terminal = path.join(root, 'tty.cjs');
  fs.writeFileSync(terminal, "Object.defineProperty(process.stdin, 'isTTY', { value: true });");
  const file = path.join(root, 'index.ts');
  const source = "import { first, second, used } from 'x';\nexport const value = used;\n";
  for (const args of [
    ['maint', '--fix'],
    ['fix', '--interactive', '--only', 'maint', '--rule', 'unused-import', '--no-verify-types'],
  ]) {
    for (const answer of ['n', 'y']) {
      fs.writeFileSync(file, source);
      const child = spawn(process.execPath, ['--require', terminal, cli, ...args, '--no-format', '--no-comments'], {
        cwd: root,
        windowsHide: true,
      });
      context.after(() => child.kill());
      const answers = ['y', answer];
      let output = '';
      let pending = '';
      child.stderr.setEncoding('utf8').on('data', (chunk: string) => (output += chunk));
      child.stdout.setEncoding('utf8').on('data', (chunk: string) => {
        output += chunk;
        pending += chunk;
        if (!pending.includes('uit: ') && !pending.includes('[y/N/a/q] ')) return;
        pending = '';
        child.stdin.write(`${answers.shift() ?? 'q'}\n`);
      });
      const status = await new Promise((resolve, reject) => {
        child.on('error', reject);
        child.on('close', resolve);
      });
      assert.equal(status, 0, output);
      assert.deepEqual(answers, [], output);
      assert.equal(
        fs.readFileSync(file, 'utf8'),
        source.replace(answer === 'y' ? 'first, second, ' : 'first, ', ''),
        output,
      );
    }
  }
});

test('a local mentioned only in JSDoc is kept', () => {
  assert.deepEqual(names('/** See {@link helper} and @see other. */\nexport const x = 1;\nconst helper = 1;\n'), []);
  assert.deepEqual(names('const gone = 1;\nexport const x = 1;\n'), ['unused-local-variable:gone']);
});

test('removing the only import line at the very end of the file stays inside the text', () => {
  for (const ending of ['', '\n', '\r\n']) {
    const [result] = fixed("import { a } from 'x';" + ending, 'unused-import');
    assert.equal(result?.after, ending);
  }
});

// `loadwise fix` stages every finding of a file together, so identical edits from findings of one
// import must collapse into one change and different ones must not overlap.
function fixEveryUnusedImport(context: TestContext, source: string, comments = false): string {
  const root = tempDirectory(context, 'unused-bindings-');
  fs.writeFileSync(path.join(root, 'package.json'), '{"type":"module"}');
  fs.mkdirSync(path.join(root, 'src'));
  const file = path.join(root, 'src', 'm.ts');
  fs.writeFileSync(file, source);
  const args = [cli, 'fix', '--all', 'maint', '--rule', 'unused-import', '--no-verify-types'];
  if (!comments) args.push('--no-comments');
  const run = spawnSync(process.execPath, args, { cwd: root, encoding: 'utf8' });
  assert.equal(run.status, 0, run.stderr + run.stdout);
  return fs.readFileSync(file, 'utf8');
}

test('removing a whole import leaves no rationale comment above the next statement', (context) => {
  assert.equal(
    fixEveryUnusedImport(context, "import type { Unused } from 'x';\nexport const v = 1;\n", true),
    'export const v = 1;\n',
  );
});

test('every unused name of one import is removed in one run, wherever it sits', (context) => {
  assert.equal(
    fixEveryUnusedImport(context, "import { c, a, b } from 'x';\nexport const v = c;\n"),
    "import { c } from 'x';\nexport const v = c;\n",
  );
  assert.equal(
    fixEveryUnusedImport(context, "import { a, c, b } from 'x';\nexport const v = c;\n"),
    "import { c } from 'x';\nexport const v = c;\n",
  );
});

test('a used default with only unused named imports keeps just the default', (context) => {
  assert.equal(
    fixEveryUnusedImport(context, "import d, { a, b } from 'x';\nexport const v = d;\n"),
    "import d from 'x';\nexport const v = d;\n",
  );
});

test('an import with every name unused is removed once', (context) => {
  assert.equal(
    fixEveryUnusedImport(context, "import d, { a, b } from 'x';\nexport const v = 1;\n"),
    'export const v = 1;\n',
  );
});

test('an unused import alone on line 1 is removed with a following import kept', (context) => {
  assert.equal(
    fixEveryUnusedImport(context, "import { a } from 'x';\nimport { c } from 'y';\nexport const v = c;\n"),
    "import { c } from 'y';\nexport const v = c;\n",
  );
});

test('an import clause holding comments is not rewritten', () => {
  const [commented] = fixed("import { a, /* keep */ b } from 'x';\nexport { b };\n", 'unused-import');
  assert.equal(commented, undefined);
  const [lineComment] = fixed("import {\n  a, // why\n  b,\n} from 'x';\nexport { b };\n", 'unused-import');
  assert.equal(lineComment, undefined);
});

// Two ids of one import carry the same rewrite; the second must read as done, not as stale.
test('--fix --only with two ids of one import applies once and reports the second as applied', (context) => {
  const root = tempDirectory(context, 'unused-bindings-only-');
  fs.writeFileSync(path.join(root, 'package.json'), '{"type":"module"}');
  fs.mkdirSync(path.join(root, 'src'));
  const file = path.join(root, 'src', 'm.ts');
  fs.writeFileSync(file, "import { a, b, c } from 'x';\nexport const v = c;\n");
  const scanRun = spawnSync(process.execPath, [cli, 'maint', '--json'], {
    cwd: root,
    encoding: 'utf8',
  });
  const ids: string[] = JSON.parse(scanRun.stdout.slice(scanRun.stdout.indexOf('{')))
    .findings.filter((finding: Finding) => finding.ruleId === 'unused-import')
    .map((finding: Finding) => finding.id);
  assert.equal(ids.length, 2, scanRun.stderr + scanRun.stdout);
  const single = spawnSync(
    process.execPath,
    [cli, 'fix', '--only', 'maint', '--id', ids[0], '--no-comments', '--no-verify-types'],
    { cwd: root, encoding: 'utf8' },
  );
  assert.equal(single.status, 0, single.stderr + single.stdout);
  assert.equal(fs.readFileSync(file, 'utf8'), "import { b, c } from 'x';\nexport const v = c;\n");
  fs.writeFileSync(file, "import { a, b, c } from 'x';\nexport const v = c;\n");
  const run = spawnSync(process.execPath, [cli, 'maint', '--fix', '--only', ids.join(','), '--no-comments'], {
    cwd: root,
    encoding: 'utf8',
  });
  assert.equal(run.status, 0, run.stderr + run.stdout);
  assert.doesNotMatch(run.stdout, /changed since the scan/);
  assert.equal(fs.readFileSync(file, 'utf8'), "import { c } from 'x';\nexport const v = c;\n");
});

test('fixing an unused import keeps a sibling that only the configured JSX factory reads', (context) => {
  const root = tempDirectory(context, 'unused-bindings-jsx-factory-');
  fs.writeFileSync(path.join(root, 'package.json'), '{"type":"module"}');
  fs.writeFileSync(
    path.join(root, 'tsconfig.json'),
    '{"compilerOptions":{"jsx":"react","jsxFactory":"h","module":"esnext","target":"es2022"}}',
  );
  fs.mkdirSync(path.join(root, 'src'));
  const file = path.join(root, 'src', 'view.tsx');
  const text = [
    "import { h, unused, label } from 'preact';",
    'export function identity(h: string) { return h; }',
    'export const view = <div>{label}</div>;',
    '',
  ].join('\n');
  fs.writeFileSync(file, text);
  const run = spawnSync(process.execPath, [cli, 'maint', '--fix', '--yes', '--no-comments'], {
    cwd: root,
    encoding: 'utf8',
  });
  assert.equal(run.status, 0, run.stderr + run.stdout);
  assert.equal(fs.readFileSync(file, 'utf8'), text.replace('h, unused, label', 'h, label'));
});

test('deletes an unused local only when its initializer cannot have effects', () => {
  const text = [
    'export function run() {',
    '  const literal = 1;',
    '  const later = () => 1;',
    '  const called = compute();',
    '  const pair = 1, other = 2;',
    '  return 0;',
    '}',
  ].join('\n');
  const results = fixed(text, 'unused-local-variable');
  assert.equal(results.length, 5);
  assert.ok(results[0]?.after.includes('  const later') && !results[0].after.includes('literal'));
  assert.ok(!results[1]?.after.includes('later'));
  assert.equal(results[2], undefined);
  assert.equal(results[3], undefined);
  assert.equal(results[4], undefined);
});

test('an annotated local with a non-literal initializer is removed only after review', () => {
  const text = [
    'export function run(branded: Branded) {',
    '  const asserted: Record<string, string> = branded;',
    '  const handler: Handler = () => 1;',
    "  const label: string = 'x';",
    '  const empty: string | undefined = undefined;',
    '  const plain = branded;',
    '  return 0;',
    '}',
  ].join('\n');
  const results = fixed(text, 'unused-local-variable');
  assert.deepEqual(
    results.map((result) => result?.requiresReview),
    [true, true, false, true, false],
  );
  assert.ok(!results[0]?.after.includes('asserted'));
  assert.ok(!results[2]?.after.includes('label'));
  assert.ok(!results[4]?.after.includes('plain'));
});

test('an annotated local initialized from a shadowing undefined parameter requires review', () => {
  const text = [
    'export function run(undefined: { value: string }) {',
    '  const checked: { value: string } = undefined;',
    '  return 0;',
    '}',
  ].join('\n');
  const [result] = fixed(text, 'unused-local-variable');
  assert.equal(result?.requiresReview, true);
  assert.ok(!result.after.includes('checked'));
});

test('a file with eval keeps its imports', () => {
  assert.deepEqual(names("import { q } from './q.js';\nexport function f() { return eval('q'); }\n"), []);
});

test('removing a whole import that shares its line with a comment or statement is refused', () => {
  const trailingComment = "import { q } from './q.js'; // keep\nexport const a = 1;\n";
  const sameLine = "import Bar from './bar.js'; /* c */ import Baz from './baz.js';\nexport const b = Baz;\n";
  for (const [source, ruleId] of [
    [trailingComment, 'unused-import'],
    [sameLine, 'unused-import'],
  ]) {
    const [result] = fixed(source, ruleId);
    assert.ok(result === undefined || result.after === source, source);
  }
});

test('a local declaration sharing its line with another statement is not removed', () => {
  const [result] = fixed('export function f() { const x = 1; return 2; }\n', 'unused-local-variable');
  assert.ok(result === undefined || result.after === 'export function f() { const x = 1; return 2; }\n');
});

test('reports only private function declarations without any observed reference', () => {
  const source = [
    'function unused() {}',
    'declare function ambient(): void;',
    'export function publicApi() {',
    '  function nestedUnused() {}',
    '  function recursive() { return recursive(); }',
    '  function throughShadow() {}',
    '  function withShadow(throughShadow: Function) { throughShadow(); }',
    '  withShadow(() => {});',
    '  /** {@link frameworkCallback} */',
    '  function frameworkCallback() {}',
    '  if (true) { function blockLocal() {} }',
    '}',
    'function renamed() {}',
    'export { renamed as alias };',
    'function handler() {}',
    'register(handler);',
    'function _reserved() {}',
  ].join('\n');
  assert.deepEqual(names(source), ['unused-local-function:unused', 'unused-local-function:nestedUnused']);
  assert.deepEqual(names('function globalFunction() {}'), []);
  assert.deepEqual(names("function accessible() {}\nexport const value = eval('accessible');"), []);
  assert.deepEqual(names(source, 'sample.ts', { noUnusedLocals: true }), []);
  assert.deepEqual(names('/* @jsx makeJsx */\nfunction makeJsx() {}\nexport const view = <div />;', 'view.tsx'), []);
});

test('dropping the last runtime name of a mixed inline-type import requires review', () => {
  const [mixed] = fixed("import { unused, type Used } from './effects';\nexport type Shape = Used;\n", 'unused-import');
  assert.deepEqual(mixed, {
    after: "import { type Used } from './effects';\nexport type Shape = Used;\n",
    requiresReview: true,
  });
  const [typeOnly] = fixed(
    "import { type Unused, type Used } from './types';\nexport type Shape = Used;\n",
    'unused-import',
  );
  assert.equal(typeOnly?.requiresReview, false);
});

test('CLI function fixes preserve execution, imports, ASI and directive boundaries', (context) => {
  const root = tempDirectory(context, 'unused-functions-');
  fs.writeFileSync(path.join(root, 'package.json'), '{"type":"module"}');
  fs.writeFileSync(path.join(root, 'effects.js'), "export const start = process.stdout.write('start ');\n");
  const file = path.join(root, 'main.js');
  const before = [
    "import './effects.js';",
    'function entry() {',
    '  function directiveMarker() {}',
    "  'custom directive';",
    '  function plainUnused() {}',
    '  const marker = process.stdout.write.bind(process.stdout)',
    "  marker('first ')",
    '  function between() {}',
    "  (() => marker('last'))()",
    '}',
    'entry();',
    '',
  ].join('\n');
  fs.writeFileSync(file, before);
  const execute = () => spawnSync(process.execPath, [file], { cwd: root, encoding: 'utf8' });
  const baseline = execute();
  assert.equal(baseline.status, 0, baseline.stderr);
  assert.equal(baseline.stdout, 'start first last');
  const fix = () =>
    spawnSync(process.execPath, [cli, 'fix', '--yes', 'maint', '--rule', 'unused-local-function'], {
      cwd: root,
      encoding: 'utf8',
    });
  const first = fix();
  assert.equal(first.status, 0, first.stderr + first.stdout);
  const after = fs.readFileSync(file);
  const edited = after.toString();
  assert.doesNotMatch(edited, /function (?:plainUnused|between|directiveMarker)/);
  assert.match(edited, /;\s*'custom directive'/);
  assert.equal(execute().stdout, baseline.stdout);
  const rescan = spawnSync(process.execPath, [cli, 'maint', '--json'], { cwd: root, encoding: 'utf8' });
  assert.equal(rescan.status, 0, rescan.stderr + rescan.stdout);
  assert.ok(!JSON.parse(rescan.stdout).findings.some((finding: Finding) => finding.ruleId === 'unused-local-function'));
  const second = fix();
  assert.equal(second.status, 0, second.stderr + second.stdout);
  assert.deepEqual(fs.readFileSync(file), after);
});

test('review a function edit when TypeScript may elide an import after removal', () => {
  const source = "import { setup } from './mod.js';\nfunction old() { setup(); }\nexport const used = 1;\n";
  assert.equal(fixed(source, 'unused-local-function')[0]?.requiresReview, true);
  assert.equal(fixed(source, 'unused-local-function', 'sample.js')[0]?.requiresReview, false);
});

test('review a variable edit when removing a read may elide an import or hide an uninitialized binding', () => {
  const source =
    "import { register } from './polyfills';\nexport function run() {\n  const unused = register;\n  return 1;\n}\n";
  assert.equal(fixed(source, 'unused-local-variable')[0]?.requiresReview, true);
  assert.equal(fixed(source, 'unused-local-variable', 'sample.js')[0]?.requiresReview, true);
  const literal =
    "import { register } from './polyfills';\nregister();\nexport function run() {\n  const unused = 1;\n  return 1;\n}\n";
  assert.equal(fixed(literal, 'unused-local-variable')[0]?.requiresReview, false);
});

test('unused identifier reads can invoke global getters or throw before initialization', () => {
  for (const source of [
    'export function run() {\n  const unused = missing;\n}',
    'export function run() {\n  const unused = later;\n  const later = 1;\n}',
    "Object.defineProperty(globalThis, 'current', { get() { return 1; } });\nconst unused = current;\nexport {};",
  ]) {
    assert.equal(fixed(source, 'unused-local-variable')[0]?.requiresReview, true);
  }
});

test('keeps emitted directive boundaries when TypeScript erases intervening declarations', () => {
  const source = [
    'export function run(value = 1) {',
    '  function unused() {}',
    '  type Local = number;',
    '  "use strict";',
    '  return value;',
    '}',
    'process.stdout.write(String(run()));',
    '',
  ].join('\n');
  const [result] = fixed(source, 'unused-local-function');
  assert.ok(result);
  assert.doesNotMatch(result.after, /function unused/);
  const execute = (text: string) =>
    spawnSync(
      process.execPath,
      [
        '--input-type=module',
        '--eval',
        ts.transpileModule(text, {
          compilerOptions: { module: ts.ModuleKind.ESNext, target: ts.ScriptTarget.ES2022 },
        }).outputText,
      ],
      { encoding: 'utf8' },
    );
  for (const input of [source, result.after]) {
    const run = execute(input);
    assert.equal(run.status, 0, run.stderr);
    assert.equal(run.stdout, '1');
  }
});

test('keeps case-insensitive classic JSX factory and runtime pragmas', () => {
  for (const pragma of ['@jsx', '@JSX']) {
    const source = `/* ${pragma} h */\nexport const view = <div />;\nfunction h() { return null; }\n`;
    assert.deepEqual(names(source, 'sample.tsx', { jsx: ts.JsxEmit.React }), []);
    assert.deepEqual(names('/* @JSXRUNTIME classic */\n' + source, 'sample.tsx', { jsx: ts.JsxEmit.ReactJSX }), []);
  }
  const fragment =
    '/* @JSXFRAG makeFragment */\nexport const view = <></>;\nfunction makeFragment() { return null; }\n';
  assert.deepEqual(names(fragment, 'sample.tsx', { jsx: ts.JsxEmit.React }), []);
});

test('review removals that may elide an implicit JSX dependency', () => {
  const jsx = 'function unused() { return <div />; }\nexport const value = 1;\n';
  for (const source of [
    "import React from './register.js';\n" + jsx,
    "/* @jsx widgets.element */\nimport * as widgets from './register.js';\n" + jsx,
    jsx,
  ]) {
    assert.equal(fixed(source, 'unused-local-function', 'sample.tsx')[0]?.requiresReview, true);
  }
  const ordinary = "import { active } from './register.js';\nfunction unused() { return 0; }\nexport { active };\n";
  assert.equal(fixed(ordinary, 'unused-local-function', 'sample.tsx')[0]?.requiresReview, false);
});

test('keeps potentially sole import.meta markers in top-level and nested functions', () => {
  const source = 'function unused() { return import.meta.url; }\nconst _private = 1;\n';
  assert.deepEqual(names(source), ['unused-local-function:unused']);
  assert.deepEqual(fixed(source, 'unused-local-function'), [undefined]);

  const nested = [
    'function used() {',
    '  function unused() { return import.meta.url; }',
    '  return 1;',
    '}',
    'used();',
    '',
  ].join('\n');
  assert.deepEqual(names(nested), ['unused-local-function:unused']);
  assert.deepEqual(fixed(nested, 'unused-local-function'), [undefined]);

  const explicit = source + 'export {};\n';
  const [result] = fixed(explicit, 'unused-local-function');
  assert.ok(result);
  assert.equal(result.requiresReview, false);
  assert.doesNotMatch(result.after, /function unused/);
  assert.equal(ts.isExternalModule(ts.createSourceFile('sample.ts', result.after, ts.ScriptTarget.Latest)), true);
});

test('batch fixes preserve import.meta when the other module marker can be deleted', (context) => {
  const root = tempDirectory(context, 'unused-function-module-');
  fs.writeFileSync(path.join(root, 'package.json'), '{"type":"module"}');
  fs.writeFileSync(path.join(root, 'dependency.ts'), 'export type Unused = string;\nexport const unusedValue = 1;\n');
  const source = 'function unused() { return import.meta.url; }\nconst _private = 1;\n';
  const typeOnly = path.join(root, 'types-only.ts');
  const value = path.join(root, 'value-import.ts');
  const bare = path.join(root, 'bare-import.ts');
  const exported = path.join(root, 'explicit-export.ts');
  const forwarded = path.join(root, 'forwarded-type.ts');
  fs.writeFileSync(typeOnly, "import type { Unused } from './dependency.js';\n" + source);
  fs.writeFileSync(value, "import { unusedValue } from './dependency.js';\n" + source);
  fs.writeFileSync(bare, "import './dependency.js';\n" + source);
  fs.writeFileSync(exported, source + 'export {};\n');
  fs.writeFileSync(forwarded, "export type { Unused } from './dependency.js';\n" + source);
  const fix = (mode: string) => {
    const run = spawnSync(process.execPath, [cli, 'fix', mode, 'maint', '--no-verify-types'], {
      cwd: root,
      encoding: 'utf8',
    });
    assert.equal(run.status, 0, run.stderr + run.stdout);
  };
  fix('--yes');
  assert.equal(fs.readFileSync(typeOnly, 'utf8'), source);
  assert.doesNotMatch(fs.readFileSync(bare, 'utf8'), /function unused/);
  assert.doesNotMatch(fs.readFileSync(exported, 'utf8'), /function unused/);
  fix('--all');
  assert.equal(fs.readFileSync(value, 'utf8'), source);
  assert.match(fs.readFileSync(forwarded, 'utf8'), /function unused/);
  for (const file of [typeOnly, value, bare, exported, forwarded]) {
    assert.ok(ts.isExternalModule(ts.createSourceFile(file, fs.readFileSync(file, 'utf8'), ts.ScriptTarget.Latest)));
  }
});

test('batch fixes preserve sloppy function behavior after removing consecutive declarations', (context) => {
  const root = tempDirectory(context, 'unused-function-directive-');
  const file = path.join(root, 'main.cjs');
  const original = [
    'function example() {',
    '  function obsolete() {}',
    '  const spare = 1;',
    '  "use strict";',
    '  return this === globalThis;',
    '}',
    'process.stdout.write(String(example()));',
    '',
  ].join('\n');
  fs.writeFileSync(file, original);
  const execute = () => spawnSync(process.execPath, [file], { cwd: root, encoding: 'utf8' });
  const before = execute();
  assert.equal(before.status, 0, before.stderr);
  assert.equal(before.stdout, 'true');
  const fix = spawnSync(process.execPath, [cli, 'fix', '--yes', 'maint'], { cwd: root, encoding: 'utf8' });
  assert.equal(fix.status, 0, fix.stderr + fix.stdout);
  assert.doesNotMatch(fs.readFileSync(file, 'utf8'), /function obsolete|const spare/);
  const after = execute();
  assert.equal(after.status, 0, after.stderr);
  assert.equal(after.stdout, before.stdout);
});

test('reviewed batch fixes preserve JavaScript statement boundaries across a removable import', (context) => {
  const root = tempDirectory(context, 'unused-function-import-boundary-');
  fs.writeFileSync(path.join(root, 'package.json'), '{"type":"module"}');
  fs.writeFileSync(path.join(root, 'dependency.js'), 'export const unusedValue = 1;\n');
  fs.writeFileSync(path.join(root, 'side-effects.js'), "process.stdout.write('bare ');\n");
  const file = path.join(root, 'main.js');
  const original = [
    "import './side-effects.js';",
    'export {};',
    "process.stdout.write('first ')",
    'function obsolete() {}',
    "import { unusedValue } from './dependency.js';",
    "(() => process.stdout.write('last'))()",
    '',
  ].join('\n');
  fs.writeFileSync(file, original);
  const execute = () => spawnSync(process.execPath, [file], { cwd: root, encoding: 'utf8' });
  const before = execute();
  assert.equal(before.status, 0, before.stderr);
  assert.equal(before.stdout, 'bare first last');
  const fix = spawnSync(process.execPath, [cli, 'fix', '--all', 'maint'], { cwd: root, encoding: 'utf8' });
  assert.equal(fix.status, 0, fix.stderr + fix.stdout);
  const edited = fs.readFileSync(file, 'utf8');
  assert.doesNotMatch(edited, /function obsolete|unusedValue/);
  assert.match(edited, /import '\.\/side-effects\.js';/);
  const after = execute();
  assert.equal(after.status, 0, after.stderr);
  assert.equal(after.stdout, before.stdout);
});

test('mapped and inferred type names and typeof parameters shadow imports', () => {
  for (const body of [
    'type M = { [T in "a"]: T }',
    'type M<S> = S extends (infer T)[] ? T : never',
    'function f(T: string): typeof T { return T; }',
  ]) {
    assert.ok(names("import { T } from './dep'; export " + body).includes('unused-import:T'));
  }
  assert.deepEqual(names("import { T } from './dep'; export type M = typeof T"), []);
});
