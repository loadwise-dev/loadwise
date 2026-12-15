import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import { checkPoolTimeout } from '../../lib/reliability/pool-timeout.js';
import { checkUncaughtException } from '../../lib/reliability/uncaught-exception.js';
import { withProgram } from '../performance/helpers.js';
import type { Finding } from '../../lib/shared/types.js';

const pgStub = [
  'export declare class Pool { constructor(config?: object | string); query(sql: string): Promise<unknown>; }',
  'export declare class Client { constructor(config?: object | string); }',
  '',
].join('\n');
const packages = { 'node_modules/pg/index.d.ts': pgStub };

function scanPool(source: string): Finding[] {
  return withProgram(source, packages, (program, sourceFile) =>
    checkPoolTimeout(sourceFile, 'main.ts', program.getTypeChecker()),
  );
}

function scanHandler(source: string, files: Readonly<Record<string, string>> = {}): Finding[] {
  return withProgram(source, files, (program, sourceFile) =>
    checkUncaughtException(sourceFile, 'main.ts', program.getTypeChecker()),
  );
}

test('pool-without-connection-timeout reports a pg Pool or Client with no timeout', () => {
  const sources = [
    "import { Pool } from 'pg';\nexport const pool = new Pool({ max: 10 });",
    "import { Pool } from 'pg';\nexport const pool = new Pool();",
    "import { Client } from 'pg';\nexport const client = new Client('postgres://localhost/db');",
    "import pg from 'pg';\nexport const pool = new pg.Pool({ connectionString: 'x' });",
    "import { Pool } from 'pg'; declare const env: { DB_URL: string }; new Pool({ connectionString: env.DB_URL });",
    "import { Client } from 'pg'; declare const url: string; new Client(url);",
  ];
  for (const source of sources) {
    const [finding] = scanPool(source);
    assert.equal(finding?.ruleId, 'pool-without-connection-timeout', source);
  }
});

test('pool-without-connection-timeout stays quiet when a timeout is set, hidden or the class is not pg', () => {
  const quiet = [
    "import { Pool } from 'pg';\nexport const pool = new Pool({ connectionTimeoutMillis: 5000 });",
    "import { Pool } from 'pg';\nconst base = { max: 1 };\nexport const pool = new Pool({ ...base });",
    "import { Pool } from 'pg';\nconst config = { max: 1 };\nexport const pool = new Pool(config);",
    "import { Pool } from 'pg';\nconst base = { max: 1 };\nexport const pool = new Pool({ connectionTimeoutMillis: 0, ...base });",
    'class Pool { constructor(public config: object) {} }\nexport const pool = new Pool({ max: 1 });',
  ];
  for (const source of quiet) assert.deepEqual(scanPool(source), [], source);
});

test('uncaught-exception-continues treats a shared script helper consistently at overlapping offsets', () => {
  const source = "process.on('uncaughtException', (error) => { console.error(error); onFailure(); });";
  const findings = (padding: string) =>
    withProgram(
      source,
      { 'helpers.ts': `const config = '${padding}'; function onFailure() { throw failure; }` },
      (program, file) => checkUncaughtException(file, 'main.ts', program.getTypeChecker()),
      { moduleDetection: ts.ModuleDetectionKind.Legacy },
    );
  assert.equal(findings(' '.repeat(20)).length, 1);
  assert.deepEqual(findings(' '.repeat(20)), findings(' '.repeat(100)));
});

test('uncaught-exception-continues reports a handler that only logs', () => {
  const sources = [
    "process.on('uncaughtException', (error) => { console.error(error); });",
    "function onCrash(error: Error) { console.error(error); }\nprocess.on('uncaughtException', onCrash);",
    "process.once('uncaughtException', function (error) { console.error(error); });",
  ];
  for (const source of sources) {
    const [finding] = scanHandler(source);
    assert.equal(finding?.ruleId, 'uncaught-exception-continues', source);
  }
});

test('uncaught-exception-continues stays quiet when the handler ends the process or cannot be read', () => {
  const quiet = [
    "process.on('uncaughtException', (error) => { console.error(error); process.exit(1); });",
    "process.on('uncaughtException', (error) => { console.error(error); process.exitCode = 1; });",
    "process.on('uncaughtException', (error) => { throw error; });",
    "function shutdown(): void {}\nprocess.on('uncaughtException', () => { shutdown(); });",
    "import { handler } from './elsewhere.js';\nprocess.on('uncaughtException', handler);",
    "process.on('SIGTERM', () => { console.log('bye'); });",
  ];
  for (const source of quiet) assert.deepEqual(scanHandler(source), [], source);
});

test('uncaught-exception-continues reads shutdown calls by whole words, not substrings', () => {
  const reported = [
    "declare function reportCrash(error: unknown): void;\nprocess.on('uncaughtException', (error) => { console.error(error); reportCrash(error); });",
    "declare const stats: { recordStopwatch(): void };\nprocess.on('uncaughtException', (error) => { console.error(error); stats.recordStopwatch(); });",
    "process.on('uncaughtException', () => { new AbortController().abort(); });",
    "declare const element: { closest(selector: string): void };\nprocess.on('uncaughtException', () => { element.closest('main'); });",
    "declare function die(): void;\nprocess.on('uncaughtException', () => { die(); });",
  ];
  for (const source of reported)
    assert.deepEqual(
      scanHandler(source).map(({ ruleId }) => ruleId),
      ['uncaught-exception-continues'],
      source,
    );
  const quiet = [
    "declare function gracefulShutdown(): void;\nprocess.on('uncaughtException', () => { gracefulShutdown(); });",
    "declare function gracefulHTTPShutdown(): void;\nprocess.on('uncaughtException', () => { gracefulHTTPShutdown(); });",
    "declare function crash(): never;\nprocess.on('uncaughtException', () => { crash(); });",
    "declare const server: { close(): void };\nprocess.on('uncaughtException', () => { server.close(); });",
    "declare function EXIT_NOW(): void;\nprocess.on('uncaughtException', () => { EXIT_NOW(); });",
    "import { exit as quit } from 'node:process';\nprocess.on('uncaughtException', () => { quit(1); });",
    "declare const server: { shutDown(): void };\nprocess.on('uncaughtException', (error) => { console.error(error); server.shutDown(); });",
    "declare function gracefulShutDown(): void;\nprocess.on('uncaughtException', () => { gracefulShutDown(); });",
    "declare function SHUT_DOWN(): void;\nprocess.on('uncaughtException', () => { SHUT_DOWN(); });",
  ];
  for (const source of quiet) assert.deepEqual(scanHandler(source), [], source);
});

test('pool-without-connection-timeout follows import aliases and reads quoted, disabled, overridden and URL options', () => {
  const reported = [
    "import { Pool as PgPool } from 'pg';\nexport const pool = new PgPool({ max: 1 });",
    "import { Pool } from 'pg';\nexport const pool = new Pool({ connectionTimeoutMillis: 0 });",
    "import { Pool } from 'pg';\nexport const pool = new Pool({ connectionTimeoutMillis: undefined });",
    "import { Pool } from 'pg';\nconst base = { max: 1 };\nexport const pool = new Pool({ ...base, connectionTimeoutMillis: 0 });",
    "import { Client } from 'pg';\nexport const client = new Client('postgres://h/db?connectionTimeoutMillis=500');",
    "import { Client } from 'pg';\nexport const client = new Client('postgres://timeout:pw@timeout.example/db?application_name=timeout');",
  ];
  for (const source of reported) {
    assert.equal(scanPool(source)[0]?.ruleId, 'pool-without-connection-timeout', source);
  }
  const quiet = [
    "import { Pool } from 'pg';\nexport const pool = new Pool({ 'connectionTimeoutMillis': 5000 });",
    "import { Pool } from 'pg';\nexport const pool = new Pool({ ['connectionTimeoutMillis']: 5000 });",
  ];
  for (const source of quiet) assert.deepEqual(scanPool(source), [], source);
});

test('uncaught-exception-continues reads prependOnceListener, same-file methods and properties', () => {
  const sources = [
    "process.prependOnceListener('uncaughtException', (error) => { console.error(error); });",
    "const handlers = { crash(error: Error) { console.error(error); } };\nprocess.on('uncaughtException', handlers.crash);",
    "const handlers = { crash: (error: Error) => { console.error(error); } };\nprocess.on('uncaughtException', handlers.crash);",
  ];
  for (const source of sources) {
    assert.equal(scanHandler(source)[0]?.ruleId, 'uncaught-exception-continues', source);
  }
});

test('uncaught-exception-continues needs the process exit code and ignores functions that are never called', () => {
  const reported = [
    "process.on('uncaughtException', (error) => { console.error(error); process.exitCode = undefined; });",
    "process.on('uncaughtException', (error) => { process.exitCode = 1; process.exitCode = undefined; });",
    "process.on('uncaughtException', (error) => { Promise.resolve().then(() => { throw error; }).catch(console.error); });",
    "process.on('uncaughtException', (error) => { const process = { exitCode: 0 }; process.exitCode = 1; console.error(error); });",
    "process.on('uncaughtException', (error) => { new Promise(() => { throw error; }).catch(console.error); });",
    "process.on('uncaughtException', (error) => { try { throw error; } finally { return; } });",
    "process.on('uncaughtException', (error) => { try { throw error; } finally { { return; } } });",
    "process.on('uncaughtException', (error) => { try { throw error; } finally { if (recover) return; else return; } });",
    "process.on('uncaughtException', (error) => { try { throw error; } finally { if (true) return; } });",
    "process.on('uncaughtException', (error) => { try { [error].forEach((value) => { throw value; }); } catch (caught) { console.error(caught); } });",
    "process.on('uncaughtException', (error) => { try { throw error; } catch (caught) { console.error(caught); } });",
    "const state = { exitCode: 0 };\nprocess.on('uncaughtException', (error) => { state.exitCode = 1; console.error(error); });",
    "process.on('uncaughtException', (error) => { const rethrow = () => { throw error; }; console.error(error); });",
  ];
  for (const source of reported) {
    assert.equal(scanHandler(source)[0]?.ruleId, 'uncaught-exception-continues', source);
  }
  const quiet = [
    "process.on('uncaughtException', (error) => { (() => { throw error; })(); });",
    "process.on('uncaughtException', (error) => { function fail() { throw error; } fail(); });",
    "let current = (error: Error) => { process.exit(1); };\ncurrent = (error: Error) => { console.error(error); };\nprocess.on('uncaughtException', current);",
    "const process = { on(event: string, listener: () => void) {} };\nprocess.on('uncaughtException', () => { console.error('x'); });",
    "process.on('uncaughtException', (error) => { try { console.error(error); } finally { throw error; } });",
    "process.on('uncaughtException', (error) => { try { throw error; } finally { if (recover) return; } });",
    "process.on('uncaughtException', (error) => { try { throw error; } finally { if (recover) log(); else return; } });",
    "process.on('uncaughtException', (error) => { try { throw error; } finally { function nested() { return; } } });",
    "process.on('uncaughtException', (error) => { try { throw error; } catch (caught) { throw caught; } });",
    "process.on('uncaughtException', (error) => { console.error(error); setTimeout(() => process.exit(1), 100); });",
  ];
  for (const source of quiet) assert.deepEqual(scanHandler(source), [], source);
});

test('uncaught-exception-continues ignores reassigned helpers and treats async helper throws as rejections', () => {
  const reported = [
    "process.on('uncaughtException', (error) => { let action = () => { throw error; }; action = () => { console.error(error); }; action(); });",
    "process.on('uncaughtException', (error) => { async function run() { throw error; } run().catch(console.error); });",
  ];
  for (const source of reported) assert.equal(scanHandler(source)[0]?.ruleId, 'uncaught-exception-continues', source);
  const quiet = [
    "process.on('uncaughtException', (error) => { const action = () => { throw error; }; action(); });",
    "process.on('uncaughtException', (error) => { function run() { throw error; } run(); });",
    "process.on('uncaughtException', (error) => { async function run() { process.exit(1); } void run(); });",
  ];
  for (const source of quiet) assert.deepEqual(scanHandler(source), [], source);
});

test('uncaught-exception-continues follows named callbacks passed to schedulers', () => {
  const quiet = [
    "process.on('uncaughtException', () => { function finish() { process.exit(1); } setTimeout(finish, 100); });",
    "process.on('uncaughtException', (error) => { const crash = () => { throw error; }; setImmediate(crash); });",
  ];
  for (const source of quiet) assert.deepEqual(scanHandler(source), [], source);
  const reported = [
    "process.on('uncaughtException', () => { function finish() { process.exit(1); } console.error('x'); });",
    "process.on('uncaughtException', () => { function finish() { process.exit(1); } setTimeout(() => { console.error('uncaught'); }, 100, finish); });",
  ];
  for (const source of reported) assert.equal(scanHandler(source)[0]?.ruleId, 'uncaught-exception-continues', source);
});

test('uncaught-exception-continues treats inline async functions and async handlers as rejection boundaries', () => {
  const reported = [
    "process.on('uncaughtException', (error) => { (async () => { throw error; })().catch(console.error); });",
    "process.on('uncaughtException', async (error) => { throw error; });",
  ];
  for (const source of reported) assert.equal(scanHandler(source)[0]?.ruleId, 'uncaught-exception-continues', source);
  const quiet = [
    "process.on('uncaughtException', (error) => { (() => { throw error; })(); });",
    "process.on('uncaughtException', async () => { process.exit(1); });",
    "process.on('uncaughtException', (error) => { void (async () => { process.exit(1); })(); });",
  ];
  for (const source of quiet) assert.deepEqual(scanHandler(source), [], source);
});

test('pool-without-connection-timeout reads every falsy timeout value and a shadowed undefined', () => {
  const reported = [
    "import { Pool } from 'pg';\nexport const pool = new Pool({ connectionTimeoutMillis: void 0 });",
    "import { Pool } from 'pg';\nexport const pool = new Pool({ connectionTimeoutMillis: null });",
    "import { Pool } from 'pg';\nexport const pool = new Pool({ connectionTimeoutMillis: false });",
    "import { Pool } from 'pg';\nexport const pool = new Pool({ connectionTimeoutMillis: 0_000 });",
  ];
  for (const source of reported) {
    assert.equal(scanPool(source)[0]?.ruleId, 'pool-without-connection-timeout', source);
  }
  const quiet = [
    "import { Pool } from 'pg';\nconst undefined = 1;\nexport const pool = new Pool({ connectionTimeoutMillis: undefined });",
    "import { Pool } from 'pg';\nconst timeout = 0;\nexport const pool = new Pool({ connectionTimeoutMillis: timeout });",
  ];
  for (const source of quiet) assert.deepEqual(scanPool(source), [], source);
});

test('pool-without-connection-timeout searches spread object literals and treats dynamic keys as unknown', () => {
  const reported = [
    "import { Pool } from 'pg';\nexport const pool = new Pool({ ...{ connectionTimeoutMillis: 0 } });",
    "import { Pool } from 'pg';\nexport const pool = new Pool({ ...{ max: 1 } });",
    "import { Pool } from 'pg';\nexport const pool = new Pool({ connectionTimeoutMillis: 5000, ...({ connectionTimeoutMillis: undefined }) });",
    "import { Pool } from 'pg';\ndeclare const key: string;\nexport const pool = new Pool({ [key]: 1, connectionTimeoutMillis: 0 });",
  ];
  for (const source of reported) {
    assert.equal(scanPool(source)[0]?.ruleId, 'pool-without-connection-timeout', source);
  }
  const quiet = [
    "import { Pool } from 'pg';\nexport const pool = new Pool({ ...{ connectionTimeoutMillis: 5000 } });",
    "import { Pool } from 'pg';\nexport const pool = new Pool({ max: 1, ...{ connectionTimeoutMillis: 5000 } });",
    "import { Pool } from 'pg';\ndeclare const a: object, b: object, flag: boolean;\nexport const pool = new Pool({ connectionTimeoutMillis: 0, ...(flag ? a : b) });",
    "import { Pool } from 'pg';\ndeclare const key: string;\nexport const pool = new Pool({ connectionTimeoutMillis: 0, [key]: 1 });",
    "import { Pool } from 'pg';\ndeclare const key: string;\nexport const pool = new Pool({ max: 1, [key]: 1 });",
    "import { Pool } from 'pg';\nexport const pool = new Pool({ [('connectionTimeoutMillis')]: 5000 });",
    "import { Pool } from 'pg';\nexport const pool = new Pool({ [`connectionTimeoutMillis`]: 5000 });",
    "import { Pool } from 'pg';\nconst connectionTimeoutMillis = 5000;\nexport const pool = new Pool({ connectionTimeoutMillis });",
    "import { Pool } from 'pg';\nexport const pool = (new Pool(({ connectionTimeoutMillis: 5000 }) as object));",
  ];
  for (const source of quiet) assert.deepEqual(scanPool(source), [], source);
});

test('uncaught-exception-continues finds the process module through imports, requires and bracket access', () => {
  const reported = [
    "import proc from 'node:process';\nproc.on('uncaughtException', (error) => { console.error(error); });",
    "import * as proc from 'process';\nproc.once('uncaughtException', (error) => { console.error(error); });",
    "const proc = require('node:process');\nproc.on('uncaughtException', (error: Error) => { console.error(error); });",
    "import process from 'node:process';\nprocess.on('uncaughtException', (error) => { console.error(error); });",
    "process['on']('uncaughtException', (error) => { console.error(error); });",
    "(process).on(('uncaughtException'), (error) => { console.error(error); });",
  ];
  for (const source of reported) {
    assert.equal(scanHandler(source)[0]?.ruleId, 'uncaught-exception-continues', source);
  }
  const quiet = [
    "const proc = require('./events.js');\nproc.on('uncaughtException', (error: Error) => { console.error(error); });",
    "import proc from './events.js';\nproc.on('uncaughtException', (error: Error) => { console.error(error); });",
    "process['on']('SIGTERM', () => { console.log('bye'); });",
    "declare const method: 'on';\nprocess[method]('uncaughtException', () => { console.error('x'); });",
  ];
  for (const source of quiet) assert.deepEqual(scanHandler(source), [], source);
});

test('uncaught-exception-continues reads the Node typings and ignores a shadowing parameter', () => {
  const files = {
    'globals.d.ts':
      'declare var process: { on(event: string, listener: (error: Error) => void): void; exit(code?: number): never; exitCode?: number };\n',
  };
  const reported = "process.on('uncaughtException', (error) => { console.error(error); });";
  assert.equal(scanHandler(reported, files)[0]?.ruleId, 'uncaught-exception-continues');
  const quiet = [
    "process.on('uncaughtException', (error) => { console.error(error); process.exit(1); });",
    "export function listen(process: { on(event: string, listener: () => void): void }) {\n  process.on('uncaughtException', () => { console.error('x'); });\n}",
  ];
  for (const source of quiet) assert.deepEqual(scanHandler(source, files), [], source);
});

test('uncaught-exception-continues reads bracket exits, void and shadowed undefined exit codes', () => {
  const reported = [
    "process.on('uncaughtException', (error) => { console['error'](error); });",
    "process.on('uncaughtException', (error) => { process.exitCode = 1; process.exitCode = void 0; });",
    "process.on('uncaughtException', (error) => { process.exitCode = 1; process.exitCode = null; });",
    "const state = { exitCode: 0 };\nprocess.on('uncaughtException', (error) => { state['exitCode'] = 1; console.error(error); });",
    "process.on('uncaughtException', (error) => { Promise.resolve()['then'](() => { throw error; }); });",
  ];
  for (const source of reported) {
    assert.equal(scanHandler(source)[0]?.ruleId, 'uncaught-exception-continues', source);
  }
  const quiet = [
    "process.on('uncaughtException', (error) => { console.error(error); process['exit'](1); });",
    "process.on('uncaughtException', (error) => { console.error(error); process['exitCode'] = 1; });",
    "process.on('uncaughtException', (error) => { console.error(error); (process.exitCode) = 1; });",
    "process.on('uncaughtException', (error) => { console.error(error); process.exitCode = 0; });",
    "const undefined = 1;\nprocess.on('uncaughtException', (error) => { console.error(error); process.exitCode = undefined; });\nexport {};",
    "process.on('uncaughtException', (error) => { Promise.resolve().then(() => console.error(error))['finally'](() => process.exit(1)); });",
  ];
  for (const source of quiet) assert.deepEqual(scanHandler(source), [], source);
});

test('uncaught-exception-continues treats only the global Promise executor as a rejection boundary', () => {
  assert.equal(
    scanHandler(
      "process.on('uncaughtException', (error) => { new (Promise)(() => { throw error; }).catch(console.error); });",
    )[0]?.ruleId,
    'uncaught-exception-continues',
  );
  const local =
    "class Promise { constructor(run: () => void) { run(); } }\nprocess.on('uncaughtException', (error) => { new Promise(() => { throw error; }); });\nexport {};";
  assert.deepEqual(scanHandler(local), []);
});

test('uncaught-exception-continues does not count an exit inside a nested function that never runs', () => {
  const reported = [
    "process.on('uncaughtException', (error) => { const exit = () => process.exit(1); console.error(error); });",
    "process.on('uncaughtException', (error) => { class Stopper { stop() { process.exit(1); } } console.error(error); });",
    "process.on('uncaughtException', (error) => { const actions = { stop() { process.exit(1); } }; console.error(error); });",
    "process.on('uncaughtException', (error) => { const stop = function () { throw error; }; console.error(error); });",
  ];
  for (const source of reported) {
    assert.equal(scanHandler(source)[0]?.ruleId, 'uncaught-exception-continues', source);
  }
  const quiet = [
    "process.on('uncaughtException', (error) => { const exit = () => process.exit(1); exit(); });",
    "process.on('uncaughtException', (error) => { class Stopper { static { process.exit(1); } } console.error(error); });",
    "process.on('uncaughtException', (error) => { class Stopper { static done = process.exit(1); } console.error(error); });",
    "process.on('uncaughtException', () => { new (class { done = process.exit(1); })(); });",
    "process.on('uncaughtException', () => { class Stopper { done = process.exit(1); } new Stopper(); });",
    "process.on('uncaughtException', () => { class Stopper { [process.exit(1)] = 1; } });",
    "export class App {\n  #shutdown(): void {}\n  start() { process.on('uncaughtException', () => { this.#shutdown(); }); }\n}",
    "process.on('uncaughtException', (error) => { (function () { process.exit(1); })(); });",
    "process.on('uncaughtException', (error) => { queueMicrotask(() => process.exit(1)); });",
  ];
  for (const source of quiet) assert.deepEqual(scanHandler(source), [], source);
});

test('uncaught-exception-continues distinguishes bracket Promise reactions from synchronous methods', () => {
  const source = [
    'const runner = { then(run: () => void) { run(); } };',
    "process.on('uncaughtException', (error) => { runner['then'](() => { throw error; }); });",
    "process.on('uncaughtException', (error) => { Promise.resolve()['then'](() => { throw error; }); });",
    'function install(thenable: PromiseLike<number>) {',
    "  process.on('uncaughtException', (error) => { thenable['then'](() => { throw error; }); });",
    '}',
    'install({ then(fulfilled) { if (fulfilled) fulfilled(1); return new Promise<never>(() => {}); } });',
  ].join('\n');
  assert.deepEqual(
    scanHandler(source).map(({ line }) => line),
    [3],
  );
});

test('uncaught-exception-continues treats an imported Bluebird executor as a rejection boundary', () => {
  const source = [
    "import Bluebird from 'bluebird';",
    "process.on('uncaughtException', (error) => { new Bluebird(() => { throw error; }); });",
  ].join('\n');
  const files = {
    'node_modules/bluebird/index.d.ts': 'export default class Bluebird { constructor(executor: () => void); }',
  };
  assert.equal(scanHandler(source, files)[0]?.ruleId, 'uncaught-exception-continues');
});

test('uncaught-exception-continues reads eager effects before assigning the exit code', () => {
  const source = [
    "process.on('uncaughtException', (error) => { process.exitCode = void (() => { throw error; })(); });",
    "process.on('uncaughtException', () => { process['exitCode'] = void process.exit(1); });",
    "process.on('uncaughtException', () => { process.exitCode = void 0; });",
  ].join('\n');
  assert.deepEqual(
    scanHandler(source).map(({ line }) => line),
    [3],
  );
});

test('uncaught-exception-continues ignores short-circuited exit-code operands', () => {
  const source = [
    "process.on('uncaughtException', () => { process.exitCode = void (false && process.exit(1)); });",
    "process.on('uncaughtException', () => { process.exitCode = void (true || process.exit(1)); });",
    "process.on('uncaughtException', () => { process.exitCode = void (true ? 0 : process.exit(1)); });",
    "process.on('uncaughtException', () => { process.exitCode = void (1 || process.exit(1)); });",
    "process.on('uncaughtException', () => { process.exitCode = void (1 ? 0 : process.exit(1)); });",
    "process.on('uncaughtException', () => { process.exitCode = void (false ?? process.exit(1)); });",
    "process.on('uncaughtException', () => { process.exitCode = void (null ?? process.exit(1)); });",
    "process.on('uncaughtException', () => { process.exitCode = void (readCondition() || process.exit(1)); });",
    "process.on('uncaughtException', () => { process.exitCode = void (true && process.exit(1)); });",
  ].join('\n');
  assert.deepEqual(
    scanHandler(source).map(({ line }) => line),
    [1, 2, 3, 4, 5, 6],
  );
});

test('uncaught-exception-continues orders exit-code writes from eager and queued right-hand sides', () => {
  const source = [
    "process.on('uncaughtException', () => { process.exitCode = void queueMicrotask(() => { process.exitCode = 1; }); });",
    "process.on('uncaughtException', () => { const mark = () => { process.exitCode = 1; }; process.exitCode = void queueMicrotask(mark); });",
    "process.on('uncaughtException', () => { process.exitCode = void (() => { process.exitCode = 1; })(); });",
    "process.on('uncaughtException', () => { process.exitCode = void 0; });",
    "process.on('uncaughtException', () => { process.exitCode = void queueMicrotask(() => { process.exitCode = undefined; }); process.exitCode = 1; });",
    "process.on('uncaughtException', () => { process.exitCode = void queueMicrotask(() => { process.exitCode = 1; }); queueMicrotask(() => { process.exitCode = undefined; }); });",
    "process.on('uncaughtException', () => { const queueMicrotask = (run: () => void) => run(); process.exitCode = void queueMicrotask(() => { process.exitCode = 1; }); });",
    "process.on('uncaughtException', () => { process.exitCode = void queueMicrotask((() => { process.exitCode = 1; })); });",
    "process.on('uncaughtException', () => { const mark = () => { process.exitCode = 1; }; queueMicrotask(mark); queueMicrotask(() => { process.exitCode = undefined; }); queueMicrotask(mark); });",
    "process.on('uncaughtException', () => { const repeat = () => { queueMicrotask(repeat); }; queueMicrotask(repeat); });",
  ].join('\n');
  assert.deepEqual(
    scanHandler(source).map(({ line }) => line),
    [3, 4, 5, 6, 7, 10],
  );
});

test('uncaught-exception-continues reads late callbacks in a wide microtask queue', () => {
  const source = [
    "process.on('uncaughtException', () => {",
    '  queueMicrotask(() => {',
    ...Array.from({ length: 32 }, () => '    queueMicrotask(() => {});'),
    '    queueMicrotask(() => { process.exit(1); });',
    '  });',
    '});',
  ].join('\n');
  assert.deepEqual(scanHandler(source), []);
});

test('uncaught-exception-continues orders fulfilled Promise reactions with queued microtasks', () => {
  const source = [
    "process.on('uncaughtException', () => { queueMicrotask(() => { Promise.resolve().then(() => { process.exitCode = 1; }); }); queueMicrotask(() => { process.exitCode = undefined; }); });",
    "process.on('uncaughtException', () => { queueMicrotask(() => { (Promise['resolve'](1))['then']((() => { process.exitCode = 1; })); }); queueMicrotask(() => { process.exitCode = undefined; }); });",
    "process.on('uncaughtException', () => { queueMicrotask(() => { Promise.resolve(unknownValue).then(() => { process.exitCode = 1; }); }); queueMicrotask(() => { process.exitCode = undefined; }); });",
    "process.on('uncaughtException', (error) => { Promise.resolve().then(() => { throw error; }); });",
    "process.on('uncaughtException', () => { Promise.resolve().then(() => { queueMicrotask(() => { process.exitCode = 1; }); }); queueMicrotask(() => { process.exitCode = undefined; }); });",
  ].join('\n');
  assert.deepEqual(
    scanHandler(source).map(({ line }) => line),
    [4],
  );
});

test('uncaught-exception-continues stays quiet when a later write may outlast a queued clear', () => {
  const clear = 'queueMicrotask(() => { process.exitCode = undefined; });';
  const asyncMark = 'async function mark() { await 0; process.exitCode = 1; }';
  const quiet = [
    `${asyncMark} ${clear} mark();`,
    `queueMicrotask(() => { process.nextTick(() => { process.exitCode = 1; }); }); ${clear}`,
    `process.nextTick(async () => { await 0; process.exitCode = 1; }); ${clear}`,
    `setTimeout(() => { process.exitCode = 1; }); queueMicrotask(async () => { await 0; process.exitCode = undefined; });`,
    `setTimeout(() => { process.exitCode = 1; }, 0); ${clear} process.exitCode = 1;`,
    `const mark = () => { process.exitCode = 1; }; ${clear} setImmediate(mark);`,
    `queueMicrotask(() => { setTimeout(() => { process.exitCode = 1; }); }); ${clear}`,
    `queueMicrotask(async () => { await 0; process.exitCode = 1; }); ${clear} process.exitCode = 1;`,
    `const mark = () => { process.exitCode = 1; }; queueMicrotask(async () => { await 0; mark(); }); ${clear}`,
  ];
  const reported = [
    `process.exitCode = 1; ${clear}`,
    `process.nextTick(() => { process.exitCode = 1; }); ${clear}`,
    `${asyncMark} mark(); ${clear}`,
    `setTimeout(() => { process.exitCode = 1; }); queueMicrotask(() => { process.exitCode = undefined; setTimeout(() => { process.exitCode = undefined; }); });`,
    `setTimeout(() => { console.error('later'); }); process.exitCode = 1; ${clear}`,
    `queueMicrotask(async () => { process.exitCode = 1; await 0; }); ${clear}`,
    `queueMicrotask(async () => { await 0; }); queueMicrotask(() => { process.exitCode = 1; }); ${clear}`,
  ];
  const source = [...quiet, ...reported]
    .map((body) => `process.on('uncaughtException', () => { ${body} });`)
    .join('\n');
  assert.deepEqual(
    scanHandler(source).map(({ line }) => line),
    reported.map((_body, index) => quiet.length + index + 1),
  );
});

test('uncaught-exception-continues evaluates call arguments before a synchronous helper', () => {
  const source = [
    "process.on('uncaughtException', () => {",
    '  const mark = (_ignored: unknown) => { queueMicrotask(() => { process.exitCode = 1; }); };',
    '  mark(queueMicrotask(() => { process.exitCode = undefined; }));',
    '  process.exitCode = 1;',
    '});',
    "process.on('uncaughtException', () => {",
    '  const clearCode = (_ignored: unknown) => { process.exitCode = undefined; };',
    '  clearCode(process.exitCode = 1);',
    '});',
  ].join('\n');
  assert.deepEqual(
    scanHandler(source).map(({ line }) => line),
    [6],
  );
});

test('uncaught-exception-continues keeps the exception context of repeated helpers', () => {
  const source = [
    "process.on('uncaughtException', (error) => {",
    '  const fail = () => { throw error; };',
    '  const handle = (_ignored: unknown) => { fail(); };',
    '  handle((() => { try { fail(); } catch {} })());',
    '});',
    "process.on('uncaughtException', (error) => {",
    '  const fail = () => { throw error; };',
    '  const handle = (_ignored: unknown) => { try { fail(); } catch {} };',
    '  handle((() => { try { fail(); } catch {} })());',
    '});',
  ].join('\n');
  assert.deepEqual(
    scanHandler(source).map(({ line }) => line),
    [6],
  );
});

test('uncaught-exception-continues skips dead exits behind signed literals and inside called helpers', () => {
  const source = [
    "process.on('uncaughtException', () => { process.exitCode = void (-1 || process.exit(1)); });",
    "process.on('uncaughtException', () => { const idle = () => false && process.exit(1); process.exitCode = void idle(); });",
    "process.on('uncaughtException', () => { const idle = () => false && process.exit(1); process.exitCode = void setTimeout(idle); });",
    "process.on('uncaughtException', () => { process.exitCode = void (-0 || process.exit(1)); });",
    "process.on('uncaughtException', () => { const stop = () => true && process.exit(1); process.exitCode = void stop(); });",
  ].join('\n');
  assert.deepEqual(
    scanHandler(source).map(({ line }) => line),
    [1, 2, 3],
  );
});

test('pool construction allows trivia and a parenthesized constructor', () => {
  for (const expression of ['new\nPool()', 'new/* connection */Pool()', 'new(Pool)()']) {
    assert.equal(scanPool("import {Pool} from 'pg'; export const pool = " + expression + ';').length, 1, expression);
  }
});
