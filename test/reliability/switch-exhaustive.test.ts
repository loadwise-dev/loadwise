import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import ts from 'typescript';
import type { SourceFile } from 'typescript';
import { withSyntax } from '../../lib/shared/analysis/compiler.js';
import { adaptProgram } from '../../lib/performance/engine/native-checker.js';
import { requireNative } from '../../lib/performance/engine/native-runtime.js';
import nativeSyntax from '../../lib/performance/engine/native-syntax.js';
import { checkSwitchExhaustive } from '../../lib/reliability/switch-exhaustive.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { withProgram } from '../performance/helpers.js';
import { requireNativeSourceFile } from '../types/native-program.js';
import type { Finding, ProgramAdapter } from '../../lib/shared/types.js';

const native = process.env.PERF_CHECK_TEST_NATIVE === '1';
const root = packagePath('test/performance/virtual-project');

function withNativeProgram<Result>(
  source: string,
  callback: (program: ProgramAdapter, sourceFile: SourceFile) => Result,
): Result {
  const { API, ModuleKind, ModuleResolutionKind } = requireNative('typescript/sync');
  const { ScriptTarget } = requireNative('typescript/ast');
  const { createFileSystemWithLib } = requireNative('typescript/fs');
  const main = path.join(root, 'main.ts');
  const api = new API();
  try {
    const snapshot = api.createSnapshot({
      fileSystem: createFileSystemWithLib([[main, source]]),
      createPrograms: [
        {
          rootFiles: [main],
          compilerOptions: {
            target: ScriptTarget.ES2022,
            module: ModuleKind.NodeNext,
            moduleResolution: ModuleResolutionKind.NodeNext,
            strict: true,
            skipLibCheck: true,
            types: [],
            lib: ['es2022'],
          },
        },
      ],
    });
    try {
      const program = snapshot.operation.createdPrograms[0];
      try {
        const adapted = adaptProgram(program, { strict: true });
        return withSyntax(nativeSyntax, () => callback(adapted, requireNativeSourceFile(program, main)));
      } finally {
        program.dispose();
      }
    } finally {
      snapshot.dispose();
    }
  } finally {
    api.close();
  }
}

function scan(source: string): Finding[] {
  const check = (program: ProgramAdapter, sourceFile: SourceFile) =>
    checkSwitchExhaustive(sourceFile, 'main.ts', program.getTypeChecker());
  return native ? withNativeProgram(source, check) : withProgram(source, {}, check);
}

function lines(...rows: string[]): string {
  return rows.join('\n') + '\n';
}

test('switch-not-exhaustive uses argument bounds for private direct callers', () => {
  const source = (invocation: string, visibility = '') =>
    lines(
      "type Action = 'env' | 'package' | 'wiring';",
      `${visibility}function apply(opts: { action: Action }) {`,
      "  switch (opts.action) { case 'env': return 1; case 'package': return 2; }",
      '}',
      invocation,
    );
  assert.deepEqual(scan(source("export const result = apply({ action: 'env' });")), []);
  assert.deepEqual(
    scan(
      source(
        "const actions: readonly Action[] = ['env', 'package']; export const run = () => { for (const action of actions) apply({ action }); };",
      ),
    ),
    [],
  );
  assert.deepEqual(
    scan(source("export const run = () => { for (const action of ['env', 'package'] as const) apply({ action }); };")),
    [],
  );
  for (const invocation of [
    "const actions: readonly Action[] = ['env']; Object.assign(actions, { 0: 'wiring' });",
    "export const actions: readonly Action[] = ['env'];",
    "const actions: readonly Action[] = ['env']; export { actions };",
  ]) {
    const [finding] = scan(
      source(invocation + ' export function run() { for (const action of actions) apply({ action }); }'),
    );
    assert.equal(finding?.ruleId, 'switch-not-exhaustive');
    assert.match(finding.message, /"wiring"/);
  }
  assert.equal(scan(source("export const result = apply({ action: 'wiring' });")).length, 1);
  assert.equal(scan(source("export const result = apply({ action: 'env' });", 'export ')).length, 1);
  assert.equal(scan(source("export const run = apply; export const result = apply({ action: 'env' });")).length, 1);
  assert.equal(scan(source("export { apply as run }; export const result = apply({ action: 'env' });")).length, 1);
  assert.deepEqual(
    scan(
      lines(
        "type Action = 'env' | 'package' | 'wiring';",
        'export function apply(action: Action) {',
        "  if (action === 'wiring') return 0;",
        "  switch (action) { case 'env': return 1; case 'package': return 2; }",
        '}',
      ),
    ),
    [],
  );
});

test('explicit this parameters do not occupy a runtime argument position', () => {
  const source = (mode: string, label: string) =>
    lines(
      "function pick(this: void, mode: 'a' | 'b', label: string) {",
      "  switch (mode) { case 'a': return label; }",
      '}',
      `export const value = pick('${mode}', '${label}');`,
    );
  assert.deepEqual(scan(source('a', 'b')), []);
  assert.equal(scan(source('b', 'a')).length, 1);
});

test('switch-not-exhaustive reports a missing literal when the function ends without returning', () => {
  const [finding] = scan(
    lines(
      "type Mode = 'a' | 'b' | 'c';",
      'export function label(mode: Mode) {',
      '  switch (mode) {',
      "    case 'a':",
      "      return 'A';",
      "    case 'b':",
      "      return 'B';",
      '  }',
      '}',
    ),
  );
  assert.equal(finding.ruleId, 'switch-not-exhaustive');
  assert.equal(finding.line, 3);
  assert.match(finding.message, /"c"/);
});

test('switch-not-exhaustive displays missing strings in UTF-16 order before escaping', () => {
  const [finding] = scan(
    lines(
      "type Mode = 'known' | 'z' | '\\uE000' | '\\u{1F600}' | 'a' | '\\n';",
      "export function label(mode: Mode) { switch (mode) { case 'known': return 1; } }",
    ),
  );
  assert.ok(finding.message.includes('no case for "\\n", "a", "z", "😀", "\uE000" and no default'), finding.message);
});

test('switch-not-exhaustive displays missing numbers in numeric order', () => {
  const [finding] = scan('export function label(mode: 11 | 2 | 7 | -3 | 12) { switch (mode) { case 7: return 1; } }');
  assert.match(finding.message, /no case for -3, 2, 11, 12 and no default/);
});

test('switch-not-exhaustive preserves the order of named enum members', () => {
  const [finding] = scan(
    lines(
      'enum Stage { Known = 0, Later = 11, Soon = 2 }',
      'export function label(stage: Stage) { switch (stage) { case Stage.Known: return 1; } }',
    ),
  );
  assert.match(finding.message, /no case for Stage\.Later, Stage\.Soon and no default/);
});

test('switch-not-exhaustive reports a missing enum member and an unset variable', () => {
  const source = lines(
    'enum Color { Red, Green, Blue }',
    'export function hex(color: Color): string {',
    '  let value: string;',
    '  switch (color) {',
    '    case Color.Red:',
    "      value = 'f00';",
    '      break;',
    '    case Color.Green:',
    "      value = '0f0';",
    '      break;',
    '  }',
    '  return value!;',
    '}',
  );
  const findings = scan(source);
  assert.deepEqual(
    findings.map(({ ruleId }) => ruleId),
    ['switch-not-exhaustive'],
  );
  assert.match(findings[0].message, /no case for Color\.Blue and no default/);
});

test('switch-not-exhaustive stays quiet when the switch is complete or the gap is harmless', () => {
  const quiet = [
    "type M = 'a' | 'b';\nexport function f(m: M) { switch (m) { case 'a': return 1; case 'b': return 2; } }",
    "type M = 'a' | 'b';\nexport function f(m: M) { switch (m) { case 'a': return 1; default: return 2; } }",
    "type M = 'a' | 'b';\nexport function f(m: M) { switch (m) { case 'a': case 'b': return 1; } }",
    "type M = 'a' | 'b' | 'c';\nexport function f(m: M) { switch (m) { case 'a': console.log(m); break; } }",
    "type M = 'a' | 'b' | 'c';\nexport function f(m: M) { switch (m) { case 'a': return 1; } return 0; }",
    "export function f(m: string) { switch (m) { case 'a': return 1; case 'b': return 2; } }",
    "type M = 'a' | 'b';\nexport function f(m: M, other: M) { switch (m) { case other: return 1; } }",
    "type M = 'a' | 'b' | 'c';\nexport function f(m: M) { let v = 0; switch (m) { case 'a': v = 1; break; } return v; }",
  ];
  for (const source of quiet) assert.deepEqual(scan(source), [], source);
});

test('switch-not-exhaustive stays quiet when the unset case is typed as undefined or the function returns nothing', () => {
  const quiet = [
    "type M = 'a' | 'b' | 'c';\nexport function f(m: M) { let v: string | undefined; switch (m) { case 'a': v = 'x'; break; } return v; }",
    "type M = 'a' | 'b' | 'c';\nasync function g(): Promise<void> {}\nexport async function f(m: M) { switch (m) { case 'a': return g(); case 'b': return; } }",
  ];
  for (const source of quiet) assert.deepEqual(scan(source), [], source);
});

test('switch-not-exhaustive matches variables by binding, not by name', () => {
  const quiet = [
    "type M = 'a' | 'b' | 'c';\nexport function f(m: M) { let value = 0; switch (m) { case 'a': value = 1; break; } function unused() { let value: string; return value; } return value; }",
    "type M = 'a' | 'b' | 'c';\nexport function f(m: M, box: { value: number }) { let value: number; switch (m) { case 'a': value = 1; break; } return box.value; }",
  ];
  for (const source of quiet) assert.deepEqual(scan(source), [], source);
});

test('switch-not-exhaustive accepts an assignment outside the switch and reports a definite-assignment variable', () => {
  const quiet = [
    "type M = 'a' | 'b' | 'c';\nexport function f(m: M) { let value: number; value = 0; switch (m) { case 'a': value = 1; break; } return value; }",
    "type M = 'a' | 'b' | 'c';\nexport function f(m: M) { let value: number; switch (m) { case 'a': value = 1; break; } value = 2; return value; }",
  ];
  for (const source of quiet) assert.deepEqual(scan(source), [], source);
  const reported = [
    "type M = 'a' | 'b' | 'c';\nexport function f(m: M, ready: boolean) { let value: number; if (ready) value = 0; switch (m) { case 'a': value = 1; break; } return value; }",
    "type M = 'a' | 'b' | null;\nexport function f(m: M) { switch (m) { case null: return 0; case 'a': return 1; } }",
    "type M = 'a' | 'b' | undefined;\nexport function f(m: M) { switch (m) { case undefined: return 0; case 'a': return 1; } }",
    "type M = 'a' | 'b';\nexport function f(m: M) { let value: number; switch (m) { case 'a': value = 1; break; } if (value > 0) return 1; return 0; }",
    "type M = 'a' | 'b' | 'c';\nexport function f(m: M) { let value: number; const init = () => { value = 0; }; switch (m) { case 'a': value = 1; break; } return value; }",
    "type M = 'a' | 'b' | 'c';\nexport function f(m: M) { let value!: number; switch (m) { case 'a': value = 1; break; } return value; }",
    "type M = 'a' | 'b' | 'c';\nexport function f(m: M) { let value: number; switch (m) { case 'a': [value] = [1]; break; } return value; }",
    "type M = 'a' | 'b' | 'c';\nexport function f(m: M) { let value: number; switch (m) { case 'a': ({ value } = { value: 1 }); break; } return value; }",
  ];
  for (const source of reported) assert.equal(scan(source)[0]?.ruleId, 'switch-not-exhaustive', source);
});

test('switch-not-exhaustive reaches switches nested in final blocks, counts null and ignores never returns', () => {
  const reported = [
    "type M = 'a' | 'b' | 'c';\nexport function f(m: M, ok: boolean) { if (ok) { switch (m) { case 'a': return 1; case 'b': return 2; } } else { return 0; } }",
    "type M = 'a' | 'b' | 'c';\nexport function f(m: M) { try { switch (m) { case 'a': return 1; case 'b': return 2; } } finally { console.log(m); } }",
    "type M = 'a' | 'b' | 'c';\nexport function f(m: M) { switch (m) { case 'a': return null; case 'b': return null; } }",
  ];
  for (const source of reported) assert.equal(scan(source)[0]?.ruleId, 'switch-not-exhaustive', source);
  const quietTail = [
    "type M = 'a' | 'b';\nexport function f(m: M) { let value: number; switch (m) { case 'a': value = 1; break; } const fallback: typeof value = 0; return fallback; }",
    "type M = 'a' | 'b';\nexport function f(m: M) { try { switch (m) { case 'a': return 1; } } finally { return 0; } }",
    "type M = 'a' | 'b';\nexport function f(m: M) { try { switch (m) { case 'a': return 1; } } finally { throw new Error('x'); } }",
    "type M = 'a' | 'b';\nexport function f(m: M) { let value: number; switch (m) { case 'a': value = 1; break; } return m === 'a' ? value : 0; }",
  ];
  for (const source of quietTail) assert.deepEqual(scan(source), [], source);
  const promiseSource =
    "type M = 'a' | 'b';\nexport function f(m: M) { switch (m) { case 'a': return Promise.resolve(); } }";
  assert.equal(scan(promiseSource)[0]?.ruleId, 'switch-not-exhaustive', promiseSource);
  const quiet =
    "type M = 'a' | 'b' | 'c';\ndeclare function fail(): never;\nexport function f(m: M) { switch (m) { case 'a': return fail(); case 'b': return fail(); } }";
  assert.deepEqual(scan(quiet), [], quiet);
});

test('switch-not-exhaustive skips unknown variables, declaration names and reads through shorthand properties', () => {
  const head = "type M = 'a' | 'b';\nexport function f(m: M) {";
  const quiet = [
    `${head} let value: unknown; switch (m) { case 'a': value = 1; break; } return value; }`,
    `${head} switch (m) { case 'a': value = 1; break; } var value: number; return 0; }`,
  ];
  for (const source of quiet) assert.deepEqual(scan(source), [], source);
  const reported = [
    `${head} let value: number; switch (m) { case 'a': value = 1; break; } return { value }; }`,
    `${head} let value: number; switch (m) { case 'a': value = 1; break; } return value; }`,
  ];
  for (const source of reported) assert.equal(scan(source)[0]?.ruleId, 'switch-not-exhaustive', source);
});

test('switch-not-exhaustive reads wrapped discriminants, cases and each declarator on its own', () => {
  const head = "type M = 'a' | 'b';\nexport function f(m: M) {";
  const reported = [
    "type M = 'a' | 'b';\nexport function f(m: M) { switch ((m)) { case 'a': return 1; } }",
    "type M = 'a' | 'b';\nexport function f(m: unknown) { switch (m as M) { case ('a'): return 1; } }",
    `${head} let first = 0, value: number; switch (m) { case 'a': value = 1; break; } return value + first; }`,
  ];
  for (const source of reported) assert.equal(scan(source)[0]?.ruleId, 'switch-not-exhaustive', source);
  const quiet = [
    `${head} let value: number, fallback = 0; value = fallback; switch (m) { case 'a': value = 1; break; } return value; }`,
    `${head} let { value }: { value: number } = { value: 0 }; switch (m) { case 'a': value = 1; break; } return value; }`,
  ];
  for (const source of quiet) assert.deepEqual(scan(source), [], source);
});

test('switch-not-exhaustive sees through parentheses and assertions on assignment targets', () => {
  const head = "type M = 'a' | 'b';\nexport function f(m: M) {";
  const reported = [
    `${head} let value: number; switch (m) { case 'a': (value) = 1; break; } return value; }`,
    `${head} let value: number; switch (m) { case 'a': [(value)] = [1]; break; } return value; }`,
  ];
  for (const source of reported) assert.equal(scan(source)[0]?.ruleId, 'switch-not-exhaustive', source);
  const quiet = [
    `${head} let value: number; switch (m) { case 'a': value = 1; break; } (value) = 2; return value; }`,
    `${head} let value: number; switch (m) { case 'a': value = 1; break; } value! = 2; return value; }`,
  ];
  for (const source of quiet) assert.deepEqual(scan(source), [], source);
});

test('switch-not-exhaustive counts code in immediately invoked functions as running', () => {
  const head = "type M = 'a' | 'b';\nexport function f(m: M, ready: boolean) {";
  const reported = [
    `${head} let value: number; switch (m) { case 'a': value = 1; break; } return (() => value)(); }`,
    `${head} let value: number; ready && (() => { value = 0; })(); switch (m) { case 'a': value = 1; break; } return value; }`,
    `${head} let value: number; (() => { if (m === 'b') return; value = 0; })(); switch (m) { case 'a': value = 1; break; } return value; }`,
  ];
  for (const source of reported) assert.equal(scan(source)[0]?.ruleId, 'switch-not-exhaustive', source);
  const quiet = [
    `${head} let value: number; (() => { value = 0; })(); switch (m) { case 'a': value = 1; break; } return value; }`,
    `${head} let value: number; (() => { value = 0; if (ready) return; })(); switch (m) { case 'a': value = 1; break; } return value; }`,
    `${head} let value: number; (() => { (() => { if (ready) return; })(); value = 0; })(); switch (m) { case 'a': value = 1; break; } return value; }`,
    `${head} let value: number; switch (m) { case 'a': value = 1; break; } return () => value; }`,
    "type M = 'a' | 'b' | 'c';\nexport function f(m: M) { switch (m) { case 'a': (() => { return 1; })(); break; case 'b': break; } }",
  ];
  for (const source of quiet) assert.deepEqual(scan(source), [], source);
});

test('switch-not-exhaustive counts a default the immediate call cannot skip', () => {
  const source = afterIife('((input = (value = 0)) => input)()');
  assert.deepEqual(scan(source), [], source);
  const spread = afterIife('((input = (value = 0)) => input)(...rest)', 'function f(m: M, rest: [number?])');
  assert.equal(scan(spread)[0]?.ruleId, 'switch-not-exhaustive', spread);
  // An explicit `this` parameter takes no argument.
  const typedThis = '(function (this: unknown, input = (value = 0)) { return input; })';
  const unfilled = afterIife(`${typedThis}()`);
  assert.deepEqual(scan(unfilled), [], unfilled);
  const filled = afterIife(`${typedThis}(n)`, 'function f(m: M, n: number)');
  assert.equal(scan(filled)[0]?.ruleId, 'switch-not-exhaustive', filled);
});

test('switch-not-exhaustive reports writes in conditional defaults and asynchronous functions', () => {
  const head = "type M = 'a' | 'b';\nexport function f(m: M, arg: number | undefined) {";
  const reported = [
    `${head} let value: number; ((input = (value = 0)) => input)(arg); switch (m) { case 'a': value = 1; break; } return value; }`,
    `${head} let value: number; (async () => { await Promise.resolve(); value = 0; })(); switch (m) { case 'a': value = 1; break; } return value; }`,
  ];
  for (const source of reported) assert.equal(scan(source)[0]?.ruleId, 'switch-not-exhaustive', source);
});

const modeHead = "type M = 'a' | 'b';\ndeclare const ready: boolean;\ndeclare function load(): Promise<number>;\n";
const unsetSwitch = "let value: number; switch (m) { case 'a': value = 1; break; }";

function afterIife(iife: string, signature = 'function f(m: M)'): string {
  return `${modeHead}export ${signature} { let value: number; ${iife}; switch (m) { case 'a': value = 1; break; } return value; }`;
}

test('switch-not-exhaustive ignores reads an earlier return can skip inside an invoked function', () => {
  const source = `${modeHead}export function f(m: M) { ${unsetSwitch} (() => { if (ready) return; console.log(value); })(); }`;
  assert.deepEqual(scan(source), [], source);
});

test('switch-not-exhaustive counts what an async invoked function runs before suspending', () => {
  const quiet = [
    afterIife('(async () => { value = 0; await load(); })()'),
    afterIife('(async () => { await load((value = 0)); })()'),
    afterIife('(async () => { if (ready) { value = 1; await load(); } else { value = 2; } })()'),
    afterIife('await (async () => { await load(); value = 0; })()', 'async function f(m: M)'),
  ];
  for (const source of quiet) assert.deepEqual(scan(source), [], source);
  const reported = [
    afterIife('(async () => { value = await load(); })()'),
    afterIife('(async () => { if (ready) await load(); value = 0; })()'),
    afterIife('(async () => { for await (const item of [load()]) value = item; })()'),
    afterIife('(async () => { await (async () => { await load(); value = 0; })(); })()'),
    afterIife('(async () => { await load(); (() => { value = 0; })(); })()'),
    `${modeHead}export function f(m: M) { ${unsetSwitch} (async () => { console.log(value); })(); }`,
  ];
  for (const source of reported) assert.equal(scan(source)[0]?.ruleId, 'switch-not-exhaustive', source);
});

test('switch-not-exhaustive accepts an invoked function that assigns on every path', () => {
  const quiet = [
    afterIife('(() => { if (ready) value = 1; else value = 2; })()'),
    afterIife('(() => { if (ready) { value = 1; return; } value = 2; })()'),
    afterIife('(() => { if (ready) return (value = 1); value = 2; })()'),
    afterIife("(() => { if (ready) throw new Error('x'); value = 2; })()"),
    afterIife('(() => { (() => { if (ready) value = 1; else value = 2; })(); })()'),
    afterIife('(() => (ready ? 0 : 1, (value = 2)))()'),
  ];
  for (const source of quiet) assert.deepEqual(scan(source), [], source);
  const reported = [
    afterIife('(() => { if (ready) return; if (ready) value = 1; else value = 2; })()'),
    afterIife('(() => { if (ready) value = 1; })()'),
    afterIife('(() => { while (ready) return; value = 2; })()'),
    afterIife('ready && (() => { if (ready) value = 1; else value = 2; })()'),
    afterIife("(async () => { if (ready) throw new Error('x'); value = 2; })()"),
    afterIife('(function* () { if (ready) value = 1; else value = 2; })()'),
  ];
  for (const source of reported) assert.equal(scan(source)[0]?.ruleId, 'switch-not-exhaustive', source);
});

test('switch-not-exhaustive treats optional call arguments as conditional', () => {
  const head = `${modeHead}declare const use: ((input?: number) => void) | undefined;\nexport function f(m: M) { let value: number;`;
  const body = "switch (m) { case 'a': value = 1; break; }";
  const source = `${head} use?.((value = 0)); ${body} return value; }`;
  assert.equal(scan(source)[0]?.ruleId, 'switch-not-exhaustive', source);
  const quiet = `${head} ${body} use?.(value); }`;
  assert.deepEqual(scan(quiet), [], quiet);
});

test('switch-not-exhaustive reports a read that runs before every write', () => {
  const declared = `${modeHead}export function f(m: M) { ${unsetSwitch}`;
  const reported = [
    `${declared} ((input: number) => { value = 0; })(value); }`,
    `${declared} console.log(value); value = 2; }`,
    `${declared} (() => { console.log(value); value = 0; })(); }`,
  ];
  for (const source of reported) assert.equal(scan(source)[0]?.ruleId, 'switch-not-exhaustive', source);
  const quiet = [
    `${declared} ((input: number) => { console.log(value); })((value = 0)); }`,
    `${declared} (() => { value = 0; })(); console.log(value); }`,
    `${declared} new (function (input: number) { console.log(value); })((value = 0)); }`,
    `${declared} (() => { if (ready) value = 1; else value = 2; console.log(value); })(); }`,
  ];
  for (const source of quiet) assert.deepEqual(scan(source), [], source);
});

function scanFile(files: Readonly<Record<string, string>>, fileName: string): Finding[] {
  const check = (program: ProgramAdapter) => {
    const sourceFile = program.getSourceFiles?.().find((file) => path.basename(file.fileName) === fileName);
    assert.ok(sourceFile);
    return checkSwitchExhaustive(sourceFile, fileName, program.getTypeChecker());
  };
  return withProgram('', files, check, { jsx: ts.JsxEmit.Preserve });
}

test('switch-not-exhaustive ignores an ambient binding at overlapping source offsets', () => {
  const source =
    "export function label(key: 'a' | 'b') { switch (key) { case 'a': value = 'ready'; break; } return value; }";
  const globals = ' '.repeat(source.indexOf('switch')) + 'declare let value: string;';
  assert.deepEqual(scanFile({ 'globals.d.ts': globals, 'main.ts': source }, 'main.ts'), []);
});

test('switch-not-exhaustive checks nullish cases alongside literal cases', () => {
  for (const missing of ['null', 'undefined']) {
    const source = `export function label(key: 'a' | 'b' | ${missing}) {
      switch (key) { case 'a': return 1; case 'b': return 2; }
    }`;
    assert.ok(scan(source)[0]?.message.includes(`no case for ${missing}`));
    assert.deepEqual(scan(source.replace('return 2;', `return 2; case ${missing}: return 0;`)), []);
  }
});

test('switch-not-exhaustive accepts a declared return type that admits undefined', () => {
  const source = (returnType: string, modifier = '') =>
    lines(
      "type Key = 'a' | 'b' | 'c';",
      `export ${modifier}function label(key: Key)${returnType} {`,
      "  switch (key) { case 'a': return 'A'; case 'b': return 'B'; }",
      '}',
    );
  for (const quiet of [
    source(': string | undefined'),
    source(': string | void'),
    source(': Promise<string | undefined>', 'async '),
  ]) {
    assert.deepEqual(scan(quiet), [], quiet);
  }
  for (const reported of [source(''), source(': string | null'), source(': Promise<string>', 'async ')]) {
    assert.equal(scan(reported)[0]?.ruleId, 'switch-not-exhaustive', reported);
  }
  // An unresolved import makes the union `any`; the annotation still says undefined is meant.
  const unresolved = "import type { Label } from 'missing-labels';\n" + source(': Label | undefined');
  assert.deepEqual(scan(unresolved.replaceAll("'A'", '({} as Label)')), [], unresolved);
  const asynchronous =
    "import type { Label } from 'missing-labels';\n" + source(': Promise<Label | undefined>', 'async ');
  assert.deepEqual(scan(asynchronous), []);
  assert.equal(scan(asynchronous.replace('async ', '')).length, 1);
});

test('switch-not-exhaustive keeps argument bounds when a case passes the receiver on', () => {
  const source = (body: string) =>
    lines(
      "type Action = 'env' | 'package' | 'wiring';",
      'declare function handOff(opts: { action: Action }): number;',
      'function apply(opts: { action: Action }) {',
      body,
      '}',
      "export const run = () => { for (const action of ['env', 'package'] as const) apply({ action }); };",
    );
  const inCase = "  switch (opts.action) { case 'env': return 1; case 'package': return handOff(opts); }";
  assert.deepEqual(scan(source(inCase)), []);
  const before = `  handOff(opts);\n${inCase}`;
  assert.equal(scan(source(before))[0]?.ruleId, 'switch-not-exhaustive');
  const assigning =
    "switch (opts.action) { case 'env': value = 1; break; case 'package': value = handOff(opts); break; }";
  const looped = `  let value: number;\n  for (let i = 0; i < 2; i++) { ${assigning} }\n  return value;`;
  assert.equal(scan(source(looped))[0]?.ruleId, 'switch-not-exhaustive');
  assert.deepEqual(scan(source(`  let value: number;\n  ${assigning}\n  return value;`)), []);
});

test('switch-not-exhaustive ignores an unset value rendered as a JSX child', () => {
  const view = (usage: string) => ({
    'view.tsx': lines(
      'declare namespace JSX { interface Element {} interface IntrinsicElements { p: { title?: string } } }',
      "type Role = 'admin' | 'member' | 'guest';",
      'export function Note({ role }: { role: Role }) {',
      '  let note;',
      "  switch (role) { case 'admin': note = 'Admins'; break; case 'member': note = 'Members'; break; }",
      `  return ${usage};`,
      '}',
    ),
  });
  assert.deepEqual(scanFile(view('<p>{note}</p>'), 'view.tsx'), []);
  assert.equal(scanFile(view('<p title={note}>x</p>'), 'view.tsx')[0]?.ruleId, 'switch-not-exhaustive');
  assert.equal(scanFile(view('<p>{note.length}</p>'), 'view.tsx')[0]?.ruleId, 'switch-not-exhaustive');
});

test('switch-not-exhaustive uses an imported readonly array as the reachable members', () => {
  const files = (declaration: string) => ({
    'order.ts': lines("export type Action = 'env' | 'package' | 'wiring';", declaration),
    'apply.ts': lines(
      "import { order, type Action } from './order.js';",
      'function apply(opts: { action: Action }) {',
      "  switch (opts.action) { case 'env': return 1; case 'package': return 2; }",
      '}',
      'export function run() { for (const action of order) apply({ action }); }',
    ),
  });
  assert.deepEqual(scanFile(files("export const order: readonly Action[] = ['env', 'package'];"), 'apply.ts'), []);
  for (const declaration of [
    "export const order: readonly Action[] = ['env', 'wiring'];",
    "export const order: Action[] = ['env', 'package'];",
    "export let order: readonly Action[] = ['env', 'package'];",
  ]) {
    assert.equal(scanFile(files(declaration), 'apply.ts')[0]?.ruleId, 'switch-not-exhaustive', declaration);
  }
});
