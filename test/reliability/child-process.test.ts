import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import type { SourceFile } from 'typescript';
import { withSyntax } from '../../lib/shared/analysis/compiler.js';
import { adaptProgram } from '../../lib/performance/engine/native-checker.js';
import { requireNative } from '../../lib/performance/engine/native-runtime.js';
import nativeSyntax from '../../lib/performance/engine/native-syntax.js';
import { checkChildProcesses } from '../../lib/reliability/child-process.js';
import { packagePath } from '../../lib/shared/package-root.js';
import { withProgram } from '../performance/helpers.js';
import { requireNativeSourceFile } from '../types/native-program.js';
import type { ProgramAdapter } from '../../lib/shared/types.js';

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

function childProcessFindings(source: string) {
  const check = (program: ProgramAdapter, sourceFile: SourceFile) =>
    checkChildProcesses(sourceFile, 'main.ts', program.getTypeChecker());
  return native ? withNativeProgram(source, check) : withProgram(source, {}, check);
}

function childProcessRules(source: string): string[] {
  return childProcessFindings(source).map(({ ruleId }) => ruleId);
}

const spawnImport = "import { spawn, fork } from 'node:child_process';\n";
const flagged = ['child-process-without-error-listener'];

function assertFlagged(sources: readonly string[]): void {
  for (const source of sources) assert.deepEqual(childProcessRules(source), flagged, source);
}

function assertQuiet(sources: readonly string[]): void {
  for (const source of sources) assert.deepEqual(childProcessRules(source), [], source);
}

test('distinguishes missed exec failures from unhandled spawn errors', () => {
  const findings = childProcessFindings(
    "import { exec, execFile, spawn, fork } from 'node:child_process';\nexec('cmd');\nexecFile('cmd');\nspawn('cmd');\nfork('worker.js');",
  );
  assert.equal(findings.length, 4);
  for (const finding of findings.slice(0, 2)) {
    assert.match(finding.message, /spawn errors internally/);
    assert.match(finding.message, /failed spawn can skip the 'exit' event/);
    assert.doesNotMatch(finding.message, /crash/);
  }
  for (const finding of findings.slice(2)) assert.match(finding.message, /parent process crashes/);
});

test('child-process-without-error-listener resolves aliased imports and every require form', () => {
  assertFlagged([
    "import { spawn as run } from 'node:child_process';\nrun('ls');",
    "import { default as cp } from 'child_process';\ncp.spawn('ls');",
    "import cp = require('child_process');\ncp.spawn('ls');",
    "var cp = require('child_process');\ncp.fork('worker.js');",
    "const cp = require('node:child_process');\ncp.spawn('ls');",
    "let { spawn: run } = require('child_process');\nrun('ls');",
    "import * as cp from 'child_process';\n(cp).spawn('ls');",
  ]);
});

test('child-process-without-error-listener resolves direct requires, bracket access and const aliases', () => {
  assertFlagged([
    "require('child_process').spawn('ls');",
    "require('node:child_process')['fork']('worker.js');",
    "import * as cp from 'child_process';\ncp['spawn']('ls');",
    "import { spawn } from 'child_process';\nconst run = spawn;\nrun('ls');",
    "import * as cp from 'child_process';\nconst { spawn } = cp;\nspawn('ls');",
    "const run = require('child_process').spawn;\nrun('ls');",
    "import * as cp from 'child_process';\nconst run = cp.spawn;\nrun('ls');",
  ]);
  assertQuiet([
    "function require(name: string) { return { spawn(command: string) {} }; }\nrequire('child_process').spawn('ls');",
    "require('spawn-wrapper').spawn('ls');",
    "import * as cp from 'child_process';\ndeclare const method: 'spawn';\ncp[method]('ls');",
    "import { spawn } from 'child_process';\nlet run = spawn;\nrun('ls');",
  ]);
});

test('child-process-without-error-listener preserves direct require bindings with a prior var declaration', () => {
  assertFlagged(["var cp; var cp = require('child_process');\ncp.spawn('ls');"]);
});

test('child-process-without-error-listener resolves a require created by Node createRequire', () => {
  assertFlagged([
    "import { createRequire as makeRequire } from 'node:module';\nconst require = makeRequire(import.meta.url);\nconst { spawn } = require('child_process');\nspawn('ls');",
  ]);
});

test('child-process-without-error-listener ignores reassigned module bindings', () => {
  assertQuiet([
    "let cp = require('child_process');\ncp = { spawn(command: string) {} };\ncp['spawn']('ls');",
    "var cp = require('child_process');\n({ cp } = replacement);\ncp.spawn('ls');",
    "let { spawn } = require('child_process');\nspawn = run;\nspawn('ls');",
  ]);
});

test('child-process-without-error-listener recognizes initialized modules before a later rebind', () => {
  const requireModule = "let cp = require('child_process');\n";
  const sharedModule = requireModule + "let second = require('node:child_process');\n{ cp.spawn = () => {}; }\n";
  const laterRebinds = '\ncp = replacement;\nsecond = replacement;';
  assertFlagged([
    requireModule + "cp.spawn('ls');\ncp = replacement;",
    requireModule + "const child = cp['spawn']('ls');\ncp = replacement;",
    requireModule + "{ cp.spawn = () => {}; }\ncp.fork('worker.js');\ncp = replacement;",
    sharedModule + "second.fork('worker.js');" + laterRebinds,
  ]);
  assertQuiet([
    requireModule + "function start() { cp.spawn('ls'); }\ncp = replacement;\nstart();",
    "if (cp) cp.spawn('ls');\nvar cp = require('child_process');\ncp = replacement;",
    requireModule + "cp.spawn = () => {};\ncp.spawn('ls');\ncp = replacement;",
    requireModule + "{ cp.spawn = () => {}; }\ncp.spawn('ls');\ncp = replacement;",
    requireModule +
      "function replaceSpawn() { cp.spawn = () => {}; }\nreplaceSpawn();\ncp.spawn('ls');\ncp = replacement;",
    sharedModule + "second.spawn('ls');" + laterRebinds,
  ]);
});

test('child-process-without-error-listener ignores replaced methods on the module object', () => {
  const requireModule = "const cp = require('child_process');\n";
  assertQuiet([
    requireModule + "cp.spawn = () => {};\ncp['spawn']('ls');",
    requireModule + "const alias = cp;\nalias['spawn'] = () => {};\ncp.spawn('ls');",
    "var cp = require('child_process');\nconst alias = cp;\nalias.spawn = () => {};\ncp.spawn('ls');",
    "let cp = require('child_process');\nconst alias = cp;\nalias['spawn'] = () => {};\ncp['spawn']('ls');",
    "var cp = require('child_process');\nconst alias = cp;\nalias.spawn = () => {};\ncp = other;\nrequire('child_process').spawn('ls');",
    "let cp = require('child_process');\nconst alias = cp;\ncp = other;\nalias.spawn = () => {};\nrequire('child_process').spawn('ls');",
  ]);
  assertFlagged([
    requireModule + "cp['spawn']('ls');",
    requireModule + "cp.spawn('ls');\ncp.spawn = () => {};",
    requireModule + "const child = cp['spawn']('ls');\ncp.spawn = () => {};",
    requireModule + "cp.fork = () => {};\ncp['spawn']('ls');",
    requireModule + "const other = { spawn() {} };\nother.spawn = () => {};\ncp['spawn']('ls');",
    requireModule +
      "let other = require('child_process');\nother = { spawn() {} };\nconst alias = other;\nalias.spawn = () => {};\ncp.spawn('ls');",
    "const alias = other;\nvar other = require('child_process');\n" +
      requireModule +
      "if (alias) alias.spawn = () => {};\ncp.spawn('ls');",
    requireModule + "const run = cp.spawn;\ncp.spawn = () => {};\nrun('ls');",
  ]);
});

test('child-process-without-error-listener preserves warnings across wrappers and non-replacing writes', () => {
  const requireModule = "const cp = require('child_process');\n";
  assertFlagged([
    requireModule + "void cp.spawn('ls');\ncp.spawn = () => {};",
    requireModule + "cp.spawn('ls');\n(cp.spawn = () => {});",
    requireModule + "cp.spawn ||= () => {};\ncp.spawn('ls');",
    requireModule + "cp.spawn ??= () => {};\ncp.spawn('ls');",
    requireModule + "if (false) { cp.spawn = () => {}; }\ncp.spawn('ls');",
  ]);
  assertQuiet([
    requireModule + "(cp.spawn = () => {});\ncp.spawn('ls');",
    requireModule + "cp.spawn &&= () => {};\ncp.spawn('ls');",
  ]);
});

test('child-process-without-error-listener reads bracket member calls and wrapped event names', () => {
  assertFlagged(
    [
      "const child = spawn('ls');\nchild['on']('close', onClose);",
      "const child = spawn('ls');\nchild['kill']();",
      "spawn('ls')['unref']();",
      "spawn('ls')['on']('close', onClose);",
      "const child = spawn('ls');\nchild.on(('close'), onClose);",
      "const child = spawn('ls');\nchild.on('close' as const, onClose);",
    ].map((source) => spawnImport + source),
  );
  assertQuiet(
    [
      "const child = spawn('ls');\nchild['on']('error', onError);",
      "const child = spawn('ls');\nchild[method]('close', onClose);",
      "spawn('ls')['on']('error', onError);",
      "spawn('ls').on('close', onClose)['once']('error', onError);",
      "const child = spawn('ls');\nchild.on('close', onClose)['on']('error', onError);",
      "const child = spawn('ls');\nchild.on(('error'), onError);",
      "const child = spawn('ls');\n(child.on)('error', onError);",
    ].map((source) => spawnImport + source),
  );
});

test('child-process-without-error-listener reads wrapped and bracket exec callbacks', () => {
  const execImport = "import { exec } from 'node:child_process';\n";
  assertFlagged(
    ["exec('ls', ({ cwd: '/' }));", "const child = exec('ls');\n(child.on)('close', onClose);"].map(
      (source) => execImport + source,
    ),
  );
  assertQuiet(
    ["exec('ls', ((error) => {}));", "exec('ls', handlers['done']);", "exec('ls', (callback));"].map(
      (source) => execImport + source,
    ),
  );
});

test('child-process-without-error-listener reads an argument array or options variable as no callback', () => {
  const execImport = "import { exec, execFile } from 'node:child_process';\n";
  assertFlagged(
    [
      "declare const file: string;\nconst args: string[] = ['status'];\nexecFile(file, args);",
      "const options = { cwd: '/' };\nexec('ls', options);",
      "declare const settings: { options: { cwd: string } };\nexec('ls', settings.options);",
      "declare const done: ((error: Error | null) => void) | undefined;\nexec('ls', done);",
      "declare function options(): { cwd: string }; exec('ls', options());",
      "declare const ready: boolean; exec('ls', ready ? () => {} : undefined);",
    ].map((source) => execImport + source),
  );
  assertQuiet(
    [
      "const args: string[] = [];\nconst done = (error: Error | null) => {};\nexecFile('git', args, done);",
      "declare const done: (error: Error | null) => void;\nexec('ls', done);",
      "declare const done: unknown;\nexec('ls', done);",
      "declare const done: any;\nexec('ls', done);",
      "class Job { done() {} run() { exec('ls', this.done.bind(this)); } }",
      "declare const ready: boolean; exec('ls', ready ? () => {} : () => {});",
    ].map((source) => execImport + source),
  );
});

test('child-process-without-error-listener recognizes registration inside a collection callback', () => {
  assertQuiet([
    spawnImport + "const child = spawn('ls');\n[onError].forEach((handler) => child.on('error', handler));",
  ]);
});

test('child-process-without-error-listener withholds every module binding after an uncertain replacement', () => {
  const sharedModule =
    "let cp = require('child_process');\nconst other = require('child_process');\nfunction patch() { cp.spawn = () => {}; }\npatch();\n";
  assertQuiet([sharedModule + "other['spawn']('ls');\ncp = {};"]);
  assertFlagged([sharedModule + "other.fork('worker.js');\ncp = {};"]);
});

test('child-process-without-error-listener orders method replacements against where an alias reads the method', () => {
  const requireModule = "const cp = require('child_process');\n";
  const replace = 'cp.spawn = () => {};\n';
  assertQuiet(
    [
      "const run = cp.spawn;\nrun('ls');",
      "const run = cp['spawn'];\nconst again = run;\nagain('ls');",
      "const { spawn } = cp;\nspawn('ls');",
      "let { spawn: run } = require('child_process');\nrun('ls');",
      "const run = require('child_process').spawn;\nrun('ls');",
    ].map((source) => requireModule + replace + source),
  );
  assertFlagged(
    [
      'const run = cp.spawn;\nconst again = run;\n' + replace + "again('ls');",
      'const { spawn } = cp;\n' + replace + "spawn('ls');",
    ].map((source) => requireModule + source),
  );
  assertFlagged(["import { spawn } from 'child_process';\n" + requireModule + replace + "spawn('ls');"]);
});

test('child-process-without-error-listener ignores error listeners that only a later call would add', () => {
  assertFlagged(
    [
      "const child = spawn('ls');\nfunction later() { child.on('error', onError); }",
      "const child = spawn('ls');\nconst later = () => child.on('error', onError);",
      "const child = spawn('ls');\nchild.on('spawn', () => child.on('error', onError));",
      "const child = spawn('ls');\nclass Watcher { attach() { child.on('error', onError); } }",
      "function run() { const child = fork('worker.js'); setTimeout(() => { child.on('error', onError); }); }",
      "class Deferred { constructor(run: (resolve: () => void, reject: () => void) => void) {} }\nconst child = spawn('ls');\nnew Deferred((resolve, reject) => { child.on('error', reject); });",
    ].map((source) => spawnImport + source),
  );
  assertQuiet(
    [
      "const child = spawn('ls');\n(() => { child.on('error', onError); })();",
      "const child = spawn('ls');\n(function () { child.once('error', onError); })();",
      "const child = spawn('ls');\nawait new Promise((resolve, reject) => { child.on('error', reject); child.on('close', resolve); });",
      "const child = spawn('ls');\nconst attach = () => child.on('error', onError);\nattach();",
      "function attach() { child.on('error', onError); }\nconst child = spawn('ls');\nattach();",
      "const child = spawn('ls');\nsetImmediate(() => register(child));",
    ].map((source) => spawnImport + source),
  );
});

test('child-process-without-error-listener follows local helpers and Promise executors only when they run', () => {
  assertFlagged(
    [
      "const child = spawn('ls');\nconst attach = () => child.on('error', onError);\nfunction later() { attach(); }",
      "const child = spawn('ls');\nfunction attach() { child.on('error', onError); }\nchild.on('spawn', () => attach());",
      "class Promise { constructor(run: (resolve: () => void, reject: () => void) => void) {} }\nconst child = spawn('ls');\nnew Promise((resolve, reject) => { child.on('error', reject); });",
    ].map((source) => spawnImport + source),
  );
  assertQuiet(
    [
      "const child = spawn('ls');\nconst attach = () => child.on('error', onError);\n(() => attach())();",
      "const child = spawn('ls');\nfunction attach() { child.on('error', onError); }\nfunction start() { attach(); }\nstart();",
      "const child = spawn('ls');\nlet attach = function () { child.on('error', onError); };\nattach();",
      "const child = spawn('ls');\nawait new Promise(((resolve, reject) => { child.on('error', reject); }));",
      "const child = spawn('ls');\nclass Holder { static { child.on('error', onError); } }",
    ].map((source) => spawnImport + source),
  );
});

test('child-process-without-error-listener reads wrapped immediate calls and calls before a helper declaration', () => {
  assertFlagged(
    [
      "const child = spawn('ls');\nattach();\nconst attach = () => child.on('error', onError);",
      "const child = spawn('ls');\n(() => attach())();\nconst attach = () => child.on('error', onError);",
      "const child = spawn('ls');\nsetup();\nfunction setup() { attach(); const attach = () => child.on('error', onError); }",
    ].map((source) => spawnImport + source),
  );
  assertQuiet(
    [
      "const child = spawn('ls');\n((() => { child.on('error', onError); }) as () => void)();",
      "const child = spawn('ls');\n(() => { child.on('error', onError); })!();",
      "const child = spawn('ls');\nconst start = () => attach();\nconst attach = () => child.on('error', onError);\nstart();",
      "const child = spawn('ls');\nattach();\nfunction attach() { child.on('error', onError); }",
      "const child = spawn('ls');\nfunction setup() { const attach = () => child.on('error', onError); attach(); }\nsetup();",
      "const child = spawn('ls');\nsetup();\nfunction setup() { const start = () => attach(); const attach = () => child.on('error', onError); start(); }",
    ].map((source) => spawnImport + source),
  );
});

test('child-process-without-error-listener follows an overloaded local helper', () => {
  assertQuiet([
    spawnImport +
      [
        "const child = spawn('ls');",
        'attach();',
        'function attach(): void;',
        'function attach(flag?: boolean): void;',
        "function attach(flag?: boolean): void { child.on('error', onError); }",
      ].join('\n'),
  ]);
});

test('child-process-without-error-listener stays quiet when a helper chain is too deep to trace', () => {
  assertQuiet([
    spawnImport +
      [
        "const child = spawn('ls');",
        'function a() { b(); }',
        'function b() { c(); }',
        'function c() { d(); }',
        'function d() { e(); }',
        "function e() { child.on('error', onError); }",
        'a();',
      ].join('\n'),
  ]);
});

test('child-process-without-error-listener reports recursive helpers that nothing else calls', () => {
  assertFlagged(
    [
      "const child = spawn('ls');\nfunction f(n) { if (n) f(n - 1); child.on('error', onError); }",
      "const child = spawn('ls');\nfunction f() { g(); child.on('error', onError); }\nfunction g() { f(); }",
    ].map((source) => spawnImport + source),
  );
  assertQuiet([
    spawnImport + "const child = spawn('ls');\nfunction f(n) { if (n) f(n - 1); child.on('error', onError); }\nf(1);",
  ]);
});

test('child-process-without-error-listener counts Array.from mappers and helpers passed to code that runs them at once', () => {
  assertQuiet(
    [
      "const child = spawn('ls');\nArray.from([onError], (handler) => child.on('error', handler));",
      "const child = spawn('ls');\nconst attach = () => child.on('error', onError);\n[1].forEach(attach);",
      "const child = spawn('ls');\n[1].map(attach);\nfunction attach() { child.on('error', onError); }",
      "const child = spawn('ls');\nconst attach = () => child.on('error', onError);\nArray.from([1], attach);",
      "const child = spawn('ls');\nconst watch = (resolve, reject) => child.on('error', reject);\nawait new Promise(watch);",
    ].map((source) => spawnImport + source),
  );
  assertFlagged(
    [
      "const child = spawn('ls');\nconst attach = () => child.on('error', onError);\nsetTimeout(attach);",
      "const child = spawn('ls');\n[1].forEach(attach);\nconst attach = () => child.on('error', onError);",
      "const child = spawn('ls');\nconst attach = () => child.on('error', onError);\nfunction later() { [1].forEach(attach); }",
      "const child = spawn('ls');\nArray.fromAsync([onError], (handler) => child.on('error', handler));",
      "const Array = { from: (items, mapper) => mapper };\nconst child = spawn('ls');\nArray.from([onError], (handler) => child.on('error', handler));",
    ].map((source) => spawnImport + source),
  );
});

test('child-process-without-error-listener counts methods and constructors that are run', () => {
  assertQuiet(
    [
      "const child = spawn('ls');\nconst watcher = { attach() { child.on('error', onError); } };\nwatcher.attach();",
      "const child = spawn('ls');\nconst watcher = { attach: () => child.on('error', onError) };\nwatcher['attach']();",
      "const child = spawn('ls');\nclass Watcher { attach() { child.on('error', onError); } }\nnew Watcher().attach();",
      "const child = spawn('ls');\nfunction Attach() { child.on('error', onError); }\nnew Attach();",
      "const child = spawn('ls');\nclass Watcher { constructor() { child.on('error', onError); } }\nnew Watcher();",
    ].map((source) => spawnImport + source),
  );
  assertFlagged(
    [
      "const child = spawn('ls');\nconst watcher = { attach() { child.on('error', onError); } };",
      "const child = spawn('ls');\nconst watcher = { attach() { child.on('error', onError); } };\nfunction later() { watcher.attach(); }",
      "const child = spawn('ls');\nfunction Attach() { child.on('error', onError); }\nfunction later() { new Attach(); }",
      "const child = spawn('ls');\nclass Watcher { constructor() { child.on('error', onError); } }",
    ].map((source) => spawnImport + source),
  );
});

test('child-process-without-error-listener does not take an unrelated member of the same name for a method', () => {
  assertFlagged(
    [
      "const child = spawn('ls');\nconst watcher = { start() { child.on('error', onError); } };\nserver.start();",
      "const child = spawn('ls');\nclass Watcher { run() { child.on('error', onError); } }\nother.run();",
      "const child = spawn('ls');\nconst watcher = { kill() { child.on('error', onError); } };\nchild.kill();",
      "const child = spawn('ls');\nconst watcher = { start() { child.on('error', onError); } };\nclass Server { boot() { this.start(); } start() {} }\nnew Server().boot();",
    ].map((source) => spawnImport + source),
  );
  assertQuiet(
    [
      "const child = spawn('ls');\nconst watcher = { attach() { child.on('error', onError); }, start() { this.attach(); } };\nwatcher.start();",
      "const child = spawn('ls');\nclass Watcher { constructor() { this.attach(); } attach() { child.on('error', onError); } }\nnew Watcher();",
      "const child = spawn('ls');\nclass Watcher { static attach() { child.on('error', onError); } }\nWatcher.attach();",
      "const child = spawn('ls');\nclass Watcher { attach() { child.on('error', onError); } }\nconst watcher = new Watcher();\nwatcher.attach();",
      "const child = spawn('ls');\nconst watcher: { attach(): void } = { attach() { child.on('error', onError); } };\nwatcher.attach();",
    ].map((source) => spawnImport + source),
  );
});

test('child-process-without-error-listener runs the constructor of a variable-bound class expression', () => {
  const watcher = "const Watcher = class { constructor() { child.on('error', onError); } };";
  assertFlagged(
    [`const child = spawn('ls');\n${watcher}`, `const child = spawn('ls');\nnew Watcher();\n${watcher}`].map(
      (source) => spawnImport + source,
    ),
  );
  assertQuiet([`const child = spawn('ls');\n${watcher}\nnew Watcher();`].map((source) => spawnImport + source));
});

test('child-process-without-error-listener covers cross-spawn, whose spawn returns a ChildProcess', () => {
  assertFlagged([
    "import spawn from 'cross-spawn';\nspawn('npm', ['install']);",
    "const spawn = require('cross-spawn');\nconst child = spawn('npm', ['install']);\nchild.on('exit', done);",
    "import { spawn } from 'cross-spawn';\nspawn('npm', ['install']);",
    "require('cross-spawn').spawn('ls');",
  ]);
  assertQuiet([
    "import spawn from 'cross-spawn';\nconst child = spawn('npm', ['install']);\nchild.on('error', onError);",
    "import spawn from 'cross-spawn';\nspawn.sync('npm', ['install']);",
    "import { spawnSync } from 'cross-spawn';\nspawnSync('npm', ['install']);",
  ]);
});

test('child-process-without-error-listener honours a replaced cross-spawn member, per module', () => {
  assertQuiet(["import spawn from 'cross-spawn';\nspawn.spawn = guardedSpawn;\nspawn.spawn('ls');"]);
  assertFlagged([
    "import * as cp from 'child_process';\nimport spawn from 'cross-spawn';\nspawn.spawn = guardedSpawn;\ncp.spawn('ls');",
    "import * as cp from 'child_process';\nimport spawn from 'cross-spawn';\ncp.spawn = guardedSpawn;\nspawn.spawn('ls');",
    "import spawn from 'cross-spawn';\nspawn.spawn = guardedSpawn;\nspawn('ls');",
  ]);
});
