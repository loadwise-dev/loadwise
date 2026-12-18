import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import { checkResourceLeaks } from '../../lib/reliability/resource-leaks.js';
import { buildFix, createFileCache, loadBuilders } from '../../lib/performance/site-fix.js';
import { verifyFix } from '../shared/fix-verification.js';
import { anyNodeModules } from '../shared/fixtures/fix-verification/package-stubs.js';
import { withProgram } from '../performance/helpers.js';
import type { Finding } from '../../lib/shared/types.js';
import { tempDirectory } from '../shared/temp-project.js';
import { reviewFirstOptInConfig } from '../shared/show-review-first.js';

const typeormStub = [
  'export declare class QueryRunner {',
  '  connect(): Promise<void>;',
  '  release(): Promise<void>;',
  '  manager: { query(sql: string): Promise<unknown> };',
  '}',
  'export declare class DataSource {',
  '  createQueryRunner(): QueryRunner;',
  '  manager: { connection: DataSource };',
  '}',
  '',
].join('\n');
const packages = {
  'node_modules/typeorm/index.d.ts': typeormStub,
  'node_modules/@types/pg/index.d.ts':
    'export class Pool { connect(): Promise<PoolClient>; query(sql: string): Promise<unknown> } export class PoolClient { query(sql: string): Promise<unknown>; release(destroy?: boolean): void }',
  'node_modules/mysql2/promise.d.ts':
    'export interface Pool { getConnection(): Promise<PoolConnection>; query(sql: string): Promise<unknown> } export interface PoolConnection { query(sql: string): Promise<unknown>; release(): void; destroy(): void }',
};
const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');

function scan(source: string, file = 'main.ts'): Finding[] {
  return withProgram(source, packages, (program, sourceFile) =>
    checkResourceLeaks(sourceFile, file, program.getTypeChecker()),
  );
}

test('a private startup timer for one module-level instance differs from a repeatable start', () => {
  const source = `
    class Manager {
      constructor() { this.#schedule(); }
      #schedule() { setTimeout(() => { setInterval(() => {}, 100); }, 1000); }
    }
    export const manager = new Manager();`;
  assert.ok(scan(source)[0].contextualReason);
  assert.equal(scan(source.replace('constructor()', 'start()'))[0].contextualReason, undefined);
  assert.equal(scan(source + 'new Manager();')[0].contextualReason, undefined);
});

test('a private cleanup for the same timer property warrants verifying the instance', () => {
  const source = `
    interface Entry { timer?: ReturnType<typeof setInterval> }
    interface Other { timer?: ReturnType<typeof setInterval> }
    class Registry {
      start(entry: Entry) { entry.timer = setInterval(() => {}, 100); }
      stop(entry: Entry) { this.clear(entry); }
      private clear(record: Entry) { clearInterval(record.timer); }
    }`;
  assert.ok(scan(source)[0].contextualReason);
  assert.equal(scan(source.replace('record: Entry', 'record: Other'))[0].contextualReason, undefined);
});

test('a public cleanup through a loop variable for the same timer property warrants verifying the instance', () => {
  const source = `
    interface Runtime { timer: ReturnType<typeof setInterval> | null }
    interface Other { timer: ReturnType<typeof setInterval> | null }
    class Service {
      private runtimes = new Map<string, Runtime>();
      private others = new Map<string, Other>();
      start() { for (const runtime of this.runtimes.values()) runtime.timer = setInterval(() => {}, 100); }
      stop() { for (const runtime of this.runtimes.values()) if (runtime.timer) clearInterval(runtime.timer); }
    }`;
  assert.ok(scan(source)[0].contextualReason);
  assert.equal(
    scan(
      source.replace(
        'for (const runtime of this.runtimes.values()) if',
        'for (const runtime of this.others.values()) if',
      ),
    )[0].contextualReason,
    undefined,
  );
});

test('interval-not-cleared leaves a timer whose callback exits the process, but not one that only logs', () => {
  const exiting = `
    function inline() { setInterval(() => process.exit(0), 1000); }
    function named() { const stop = () => { log(); process.exit(0); }; setInterval(stop, 1000); }`;
  assert.deepEqual(ruleIds(exiting), []);
  const conditional = (body: string) => `function poll(alive: () => boolean) { setInterval(() => { ${body} }, 1000); }`;
  for (const body of [
    'if (!alive()) process.exit(0);',
    'alive() && process.exit(0);',
    'alive() ? 0 : process.exit(0);',
  ])
    assert.deepEqual(ruleIds(conditional(body)), ['interval-not-cleared']);
  assert.deepEqual(ruleIds('function poll() { setInterval(() => console.log(1), 1000); }'), ['interval-not-cleared']);
});

test('interval-not-cleared is kept when the exit sits in a function the callback only defines', () => {
  const nested = 'function poll() { setInterval(() => { const stop = () => process.exit(0); log(stop); }, 1000); }';
  assert.deepEqual(ruleIds(nested), ['interval-not-cleared']);
});

function ruleIds(source: string): string[] {
  return scan(source).map(({ ruleId }) => ruleId);
}

function lines(...rows: string[]): string {
  return rows.join('\n') + '\n';
}

// Builds the fix for the only finding, the way `loadwise rel --fix` does, and returns the changed text.
async function fixedHunks(context: TestContext, source: string) {
  await loadBuilders();
  const directory = tempDirectory(context, 'loadwise-leak-fix-');
  fs.writeFileSync(path.join(directory, 'loadwise.config.json'), reviewFirstOptInConfig);
  const file = path.join(directory, 'main.ts');
  fs.writeFileSync(file, source);
  const [finding] = scan(source, file);
  assert.ok(finding, 'a finding to fix');
  const fix = buildFix({ ...finding, file }, createFileCache());
  return fix;
}

test('file-handle-not-closed reports a handle that is never closed or closed outside finally', () => {
  const never = lines(
    "import { open } from 'node:fs/promises';",
    'export async function head(path: string) {',
    "  const handle = await open(path, 'r');",
    '  const { size } = await handle.stat();',
    '  return size;',
    '}',
  );
  const [finding] = scan(never);
  assert.equal(finding.ruleId, 'file-handle-not-closed');
  assert.equal(finding.line, 3);
  assert.match(finding.message, /never called/);
  const afterWork = lines(
    "import * as fsp from 'fs/promises';",
    'export async function head(path: string) {',
    "  const handle = await fsp.open(path, 'r');",
    '  await handle.readFile();',
    '  await handle.close();',
    '}',
  );
  const [outside] = scan(afterWork);
  assert.match(outside.message, /not in a finally block/);
});

test('file-handle-not-closed reports a handle closed only in catch, used or not', () => {
  const header = "import { open } from 'node:fs/promises';\n";
  const sources = [
    'export async function f(path: string, work: () => Promise<void>) { const handle = await open(path); try { await work(); } catch { await handle.close(); } }',
    'export async function f(path: string) { const handle = await open(path); try { await handle.stat(); } catch { await handle.close(); } }',
  ];
  for (const source of sources) {
    const findings = scan(header + source);
    assert.deepEqual(
      findings.map(({ ruleId }) => ruleId),
      ['file-handle-not-closed'],
      source,
    );
    assert.match(findings[0].message, /runs only when an error is caught, so the success path leaves it unreleased/);
  }
});

test('file-handle-not-closed follows fs.promises, aliases and require', () => {
  const sources = [
    "import fs from 'node:fs';\nasync function f() { const h = await fs.promises.open('a'); await h.stat(); }",
    "import { promises as p } from 'fs';\nasync function f() { const h = await p.open('a'); await h.stat(); }",
    "import { promises } from 'fs';\nasync function f() { const h = await promises.open('a'); await h.stat(); }",
    "import { open as openFile } from 'fs/promises';\nasync function f() { const h = await openFile('a'); await h.stat(); }",
    "const { open } = require('fs/promises');\nasync function f() { const h = await open('a'); await h.stat(); }",
  ];
  for (const source of sources) assert.deepEqual(ruleIds(source), ['file-handle-not-closed'], source);
});

test('file-handle-not-closed stays quiet when the handle is safe or not an fs handle', () => {
  const quiet = [
    "import { open } from 'fs/promises';\nasync function f() { const h = await open('a'); try { await h.stat(); } finally { await h.close(); } }",
    "import { open } from 'fs/promises';\nasync function f() { await using h = await open('a'); await h.stat(); }",
    "import { open } from 'fs/promises';\nasync function f() { const h = await open('a'); return h; }",
    "import { open } from 'fs/promises';\nasync function f(reg: Set<unknown>) { const h = await open('a'); reg.add(h); await h.stat(); }",
    "import { open } from 'fs/promises';\nclass A { h?: unknown; async f() { const h = await open('a'); this.h = h; } }",
    "import { open } from 'fs/promises';\nasync function f() { const h = await open('a'); return h.createReadStream(); }",
    "import { open } from 'fs/promises';\nasync function f() { const h = await open('a'); await h.close(); }",
    "import { open } from 'fs';\nfunction f() { const h = open('a', () => {}); return h; }",
    "async function open(path: string) { return path; }\nasync function f() { const h = await open('a'); return h.length; }",
    "import { open } from 'fs/promises';\nasync function f() { const h = await open('a'); try { await h.stat(); } finally { await h?.close(); } }",
  ];
  for (const source of quiet) assert.deepEqual(ruleIds(source), [], source);
});

test('file-handle-not-closed flags readableWebStream without autoClose: true and keeps explicit autoClose or return quiet', () => {
  const leaking = [
    "import { open } from 'node:fs/promises';\nexport async function bytes(p: string) { const file = await open(p); let size = 0; for await (const chunk of file.readableWebStream()) size += chunk.byteLength; return size; }",
    "import { open } from 'node:fs/promises';\nexport async function bytes(p: string) { const file = await open(p); for await (const chunk of file.readableWebStream({ autoClose: false })) void chunk; }",
    "import { open } from 'node:fs/promises';\nexport async function bytes(p: string) { const file = await open(p); file.createReadStream({ autoClose: false }); }",
    "import { open } from 'node:fs/promises';\nexport async function bytes(p: string) { const file = await open(p); file.createReadStream({ autoClose: false, autoClose: false }); }",
  ];
  for (const source of leaking) {
    const [finding, ...rest] = scan(source);
    assert.equal(rest.length, 0, source);
    assert.deepEqual([finding?.ruleId, finding?.line, finding?.column], ['file-handle-not-closed', 2, 48], source);
  }

  const quiet = [
    "import { open } from 'node:fs/promises';\nexport async function bytes(p: string) { const file = await open(p); for await (const chunk of file.readableWebStream({ autoClose: true })) void chunk; }",
    "import { open } from 'node:fs/promises';\nexport async function bytes(p: string) { const file = await open(p); for await (const chunk of file.createReadStream({ autoClose: false, ...{ autoClose: true } })) void chunk; }",
    "import { open } from 'node:fs/promises';\nexport async function bytes(p: string) { const file = await open(p); const options = { autoClose: true }; for await (const chunk of file.readableWebStream(options)) void chunk; }",
    "import { open } from 'node:fs/promises';\nexport async function bytes(p: string) { const file = await open(p); const stream = file.readableWebStream(); return stream; }",
    "import { open } from 'node:fs/promises';\nexport async function bytes(p: string) { const file = await open(p); return file.readableWebStream(); }",
    "import { open } from 'node:fs/promises';\nexport async function bytes(p: string) { const file = await open(p); return file.createWriteStream(); }",
  ];
  for (const source of quiet) assert.deepEqual(ruleIds(source), [], source);
});

test('query-runner-not-released recognises TypeORM data sources and ignores other owners', () => {
  const header = "import { DataSource } from 'typeorm';\n";
  const leaking = [
    'async function f(source: DataSource) { const runner = source.createQueryRunner(); await runner.connect(); }',
    'async function f(source: DataSource) { const runner = source.manager.connection.createQueryRunner(); await runner.manager.query("x"); await runner.release(); }',
  ];
  for (const body of leaking) assert.deepEqual(ruleIds(header + body), ['query-runner-not-released'], body);
  const quiet = [
    'async function f(source: DataSource) { const runner = source.createQueryRunner(); try { await runner.connect(); } finally { await runner.release(); } }',
    'function f(source: DataSource) { const runner = source.createQueryRunner(); return runner; }',
    'class A { runner?: unknown; f(source: DataSource) { const runner = source.createQueryRunner(); this.runner = runner; } }',
    'async function f(source: DataSource, run: (runner: unknown) => Promise<void>) { const runner = source.createQueryRunner(); await run(runner); }',
    'async function f(factory: { createQueryRunner(): { release(): void } }) { const runner = factory.createQueryRunner(); void runner; }',
  ];
  for (const body of quiet) assert.deepEqual(ruleIds(header + body), [], body);
});

test('package-owned database checkouts are released or handed off on each path', () => {
  const header =
    "import type { Pool as PgPool } from 'pg';\nimport type { Pool as MysqlPool } from 'mysql2/promise';\n";
  for (const [pool, acquire] of [
    ['PgPool', 'connect'],
    ['MysqlPool', 'getConnection'],
  ]) {
    const specimen = (body: string) =>
      `${header}async function run(pool: ${pool}, skip: boolean, audit: () => Promise<void>) { const connection = await pool.${acquire}(); ${body} }`;
    for (const leaking of [
      "await connection.query('SELECT 1');",
      'if (skip) return; connection.release();',
      "if (skip) throw new Error('retry'); connection.release();",
      "if (skip) return; try { await connection.query('SELECT 1'); } finally { connection.release(); }",
      "if (skip) { if (Math.random() > 0.5) connection.release(); return; } try { await connection.query('SELECT 1'); } finally { connection.release(); }",
      "await connection.query('SELECT 1'); connection.release();",
      "try { await connection.query('SELECT 1'); } finally { if (skip) connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { skip && connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { skip || connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { skip ?? connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { skip ? connection.release() : undefined; }",
      "try { await connection.query('SELECT 1'); } finally { if (skip) return; connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { if (skip) throw new Error('aborted'); connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { if (skip) return connection.release((() => { throw new Error('aborted'); })()); connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { if (skip) return Math.random() > 0.5 ? connection.release() : undefined; connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { await audit(); connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { const audited = await audit(); connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { try { const audited = await audit(); connection.release(); } catch {} }",
      "try { await connection.query('SELECT 1'); } finally { for (const value of []) { connection.release(); } }",
      "try { await connection.query('SELECT 1'); } finally { while (false) connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { for (; false;) connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { if (skip) return; connection && connection.release(); }",
      'connection && (await audit());',
    ]) {
      const source = specimen(leaking);
      const expectedColumn = source.split('\n')[2].indexOf('connection =') + 1;
      assert.deepEqual(
        scan(source).map(({ ruleId, line, column }) => [ruleId, line, column]),
        [['db-pool-client-not-released', 3, expectedColumn]],
        `${pool}: ${leaking}`,
      );
    }
    for (const safe of [
      "try { if (skip) return; await connection.query('SELECT 1'); } finally { connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { if (skip) connection.release(); else connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { if (connection) connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { connection && connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { skip ? connection.release() : connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { if (skip) { connection.release(); return; } connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { if (skip) { connection.release(undefined); return; } connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { if (skip) return connection.release(); connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { if (false) return; connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { await Promise.resolve(1); connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { const audited = await Promise.resolve(1); connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { const audited = await 1; connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { try { const audited = await audit(); } catch {} connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { for (const value of [1]) connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { do { connection.release(); } while (false); }",
      "try { await connection.query('SELECT 1'); } finally { for (const value of []) {} connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { try { await audit(); } catch {} connection.release(); }",
      "try { await connection.query('SELECT 1'); } finally { connection.release(); await audit(); }",
      'return connection;',
      'return connection || undefined;',
      'connection.release();',
      "if (skip) { connection.release(); return; } try { await connection.query('SELECT 1'); } finally { connection.release(); }",
      "try { if (skip) throw new Error('retry'); } catch {} connection.release();",
      'try { if (skip) return; } finally { try { await audit(); } finally { connection.release(); } }',
    ])
      assert.deepEqual(ruleIds(specimen(safe)), [], `${pool}: ${safe}`);
    const hoisted = (body: string) => `${header}async function run(pool: ${pool}, enabled: boolean) { ${body} }`;
    assert.deepEqual(
      ruleIds(
        hoisted(
          `if (enabled) { var connection = await pool.${acquire}(); } else { return; } try { await connection.query('SELECT 1'); } finally { connection.release(); }`,
        ),
      ),
      [],
    );
    assert.deepEqual(
      ruleIds(
        hoisted(`const connection = await pool.${acquire}(); connection.release(); return connection !== undefined;`),
      ),
      [],
    );
    const varCheckout = (body: string) =>
      `${header}async function run(pool: ${pool}) { try { var connection = await pool.${acquire}(); ${body} }`;
    assert.deepEqual(ruleIds(varCheckout('} finally { connection?.release(); }')), []);
    assert.deepEqual(ruleIds(varCheckout('} finally { await audit(); }')), ['db-pool-client-not-released']);
  }

  assert.deepEqual(ruleIds(header + "async function run(pool: PgPool) { await pool.query('SELECT 1'); }"), []);
  assert.deepEqual(
    ruleIds(
      'async function run(pool: { connect(): Promise<{release(): void}> }) { const client = await pool.connect(); void client; }',
    ),
    [],
  );
  assert.deepEqual(
    ruleIds(
      header +
        'async function run(pool: MysqlPool) { const connection = await pool.getConnection(); connection.destroy(); }',
    ),
    [],
  );
});

test('browser-not-closed covers Playwright and Puppeteer launches', () => {
  const leaking = [
    "import { chromium } from 'playwright';\nasync function f() { const browser = await chromium.launch(); await browser.newPage(); }",
    "import playwright from 'playwright';\nasync function f() { const browser = await playwright.firefox.launch(); await browser.newPage(); await browser.close(); }",
    "import { webkit } from 'playwright-core';\nasync function f() { const context = await webkit.launchPersistentContext('dir'); await context.newPage(); }",
    "import puppeteer from 'puppeteer';\nasync function f() { const browser = await puppeteer.launch(); await browser.newPage(); }",
    "import * as pptr from 'puppeteer-core';\nasync function f() { const browser = await pptr.connect({}); await browser.newPage(); }",
  ];
  for (const source of leaking) assert.deepEqual(ruleIds(source), ['browser-not-closed'], source);
  const quiet = [
    "import puppeteer from 'puppeteer';\nasync function f() { const browser = await puppeteer.launch(); try { await browser.newPage(); } finally { await browser.close(); } }",
    "import puppeteer from 'puppeteer';\nasync function f() { const browser = await puppeteer.connect({}); try { await browser.newPage(); } finally { await browser.disconnect(); } }",
    "import { chromium } from 'playwright';\nasync function f() { const browser = await chromium.launch(); return browser; }",
    "import { chromium } from 'playwright';\nclass A { b?: unknown; async f() { const browser = await chromium.launch(); this.b = browser; } }",
    "import { chromium } from 'playwright';\nasync function f(keep: (b: unknown) => void) { const browser = await chromium.launch(); keep(browser); }",
    "import { chromium } from 'playwright';\nasync function f() { const browser = await chromium.launch(); process.on('exit', () => browser.close()); }",
    "import { chromium } from 'playwright';\nasync function f() { const browser = await chromium.launch(); return { browser }; }",
    "import { test } from '@playwright/test';\nimport { chromium } from 'playwright';\ntest('x', async () => { const browser = await chromium.launch(); await browser.newPage(); });",
    'const puppeteer = { launch: async () => ({ close: async () => {} }) };\nasync function f() { const browser = await puppeteer.launch(); await browser.close(); }',
  ];
  for (const source of quiet) assert.deepEqual(ruleIds(source), [], source);
});

test('a catch release does not cover a skipped success-path release', () => {
  const source = (cleanup: string) => `import { open } from 'node:fs/promises';
    async function read(skip: boolean) {
      const handle = await open('a');
      try { await handle.stat(); ${cleanup} }
      catch { await handle.close(); }
    }`;
  assert.deepEqual(ruleIds(source('if (skip) await handle.close();')), ['file-handle-not-closed']);
  assert.deepEqual(ruleIds(source('if (skip) return; await handle.close();')), ['file-handle-not-closed']);
  assert.deepEqual(ruleIds(source('if (skip) await handle.close(); else await handle.close();')), []);
  assert.deepEqual(ruleIds(source('await handle.close();')), []);
});

test('long-lived and fully released resources are not reported', () => {
  const header = "import puppeteer from 'puppeteer';\nimport { open } from 'node:fs/promises';\n";
  const quiet = [
    'export const browser = await puppeteer.launch();',
    "const browser = await puppeteer.launch();\ndeclare const app: { get(path: string, handler: () => Promise<void>): void };\napp.get('/', async () => { await browser.newPage(); });",
    'async function f() { const browser = await puppeteer.launch(); const run = async () => { await browser.newPage(); }; void run; }',
    "async function f() { const h = await open('a'); try { await h.stat(); await h.close(); } catch (error) { await h.close(); throw error; } }",
  ];
  for (const body of quiet) assert.deepEqual(ruleIds(header + body), [], body);
  const closedOnlyOnSuccess =
    "async function f() { const h = await open('a'); try { await h.stat(); await h.close(); } catch (error) { throw error; } }";
  assert.deepEqual(ruleIds(header + closedOnlyOnSuccess), ['file-handle-not-closed']);
});

test('interval-not-cleared leaves a discarded timer in a constructor or lifecycle hook alone', () => {
  const quiet = [
    'export class Service { constructor() { setInterval(poll, 1000); } }',
    'export class Service { onModuleInit() { setInterval(poll, 1000); } }',
    'export class Service { onApplicationBootstrap() { void setInterval(poll, 1000); } }',
    'export function init() { setInterval(poll, 1000); }',
    'export function register() { setInterval(poll, 1000); }',
  ];
  for (const body of quiet) assert.deepEqual(ruleIds(body + '\nfunction poll() {}\n'), [], body);
});

test('resource rules skip test, vendored and generated files', () => {
  const source =
    "import { open } from 'fs/promises';\nasync function f() { const h = await open('a'); await h.stat(); }";
  assert.equal(scan(source, 'src/a.ts').length, 1);
  assert.deepEqual(scan(source, 'src/a.test.ts'), []);
  assert.deepEqual(scan(source, 'test/helpers/a.ts'), []);
  assert.deepEqual(scan(source, 'vendor/a.ts'), []);
  assert.deepEqual(scan('// @generated\n' + source, 'src/a.ts'), []);
});

test('interval-not-cleared reports discarded and never-cleared handles inside functions', () => {
  const leaking = [
    'export function watch() { setInterval(poll, 1000); }',
    'export function watch() { const timer = setInterval(poll, 1000); void timer.hasRef(); }',
    'class Poller { start() { this.timer = setInterval(poll, 1000); } }',
    'class Poller { timer: unknown; start() { this.timer = setInterval(poll, 1000); } stop() { this.timer = undefined; } }',
    "import { setInterval } from 'node:timers';\nexport function watch() { setInterval(poll, 1000); }",
    'export function watch() { globalThis.setInterval(poll, 1000); }',
    'export function watch() { global.setInterval(poll, 1000); }',
    'export function watch() { self.setInterval(poll, 1000); }',
    "import * as timers from 'node:timers'; export function watch() { timers.setInterval(poll, 1000); }",
    "app.get('/x', () => { setInterval(poll, 1000); });",
  ];
  for (const body of leaking) {
    const source =
      body +
      '\nfunction poll(..._: unknown[]) {}\ndeclare const app: { get(path: string, handler: () => void): void };\n';
    assert.deepEqual(ruleIds(source), ['interval-not-cleared'], body);
  }
});

test('interval-not-cleared stays quiet for cleared, owned, startup and framework intervals', () => {
  const quiet = [
    'setInterval(poll, 1000);',
    'const timer = setInterval(poll, 1000);',
    'export function watch(self: CustomTimers) { self.setInterval(poll, 1000); }',
    "import * as timers from './custom'; export function watch() { timers.setInterval(poll, 1000); }",
    'export function watch() { const timer = setInterval(poll, 1000); return () => clearInterval(timer); }',
    'export function watch() { const timer = setInterval(() => { if (done()) clearInterval(timer); }, 1000); }',
    'export function watch() { return setInterval(poll, 1000); }',
    'export function watch(timers: unknown[]) { timers.push(setInterval(poll, 1000)); }',
    'export function watch() { setInterval(poll, 1000).unref(); }',
    'export function watch() { const timer = setInterval(poll, 1000); timer.unref(); }',
    'class Poller { timer: unknown; start() { this.timer = setInterval(poll, 1000); } stop() { clearInterval(this.timer as number); } }',
    'async function main() { setInterval(poll, 1000); }',
    '(async () => { setInterval(poll, 1000); })();',
    'declare const server: { listen(callback: () => void): void };\nserver.listen(() => { setInterval(poll, 1000); });',
    'export function setInterval(handler: () => void) { handler(); }\nexport function run() { setInterval(poll); }',
    "import { setInterval } from 'node:timers/promises';\nexport function watch() { setInterval(1000); }",
    'declare function useEffect(effect: () => void): void;\nfunction Clock() { useEffect(() => { setInterval(poll, 1000); }, []); }',
    "import { useEffect } from 'react';\nfunction Clock() { useEffect(() => { setInterval(poll, 1000); }, []); }",
    "import { onMounted } from 'vue';\nexport default { setup() { onMounted(() => { setInterval(poll, 1000); }); } };",
    "import { Component } from '@angular/core';\nexport class A { ngOnInit() { setInterval(poll, 1000); } }",
    'export class A { ngOnInit() { setInterval(poll, 1000); } }',
  ];
  for (const body of quiet) {
    const source = body + '\nfunction poll(..._: unknown[]) {}\nfunction done() { return true; }\n';
    assert.deepEqual(ruleIds(source), [], body);
  }
});

test('interval-not-cleared reads Angular, Svelte and Solid files outside their lifecycle hooks', () => {
  const leaking = [
    "import { onMount } from 'svelte';\nexport function refresh() { setInterval(poll, 1000); }",
    "import { createEffect } from 'solid-js';\nexport function Clock() { setInterval(poll, 1000); return null; }",
    "import { Injectable } from '@angular/core';\n@Injectable()\nexport class Poller { timer: unknown; begin() { this.timer = setInterval(poll, 1000); } }",
  ];
  for (const body of leaking)
    assert.deepEqual(ruleIds(body + '\nfunction poll() {}\n'), ['interval-not-cleared'], body);
  const quiet = [
    "import { onMount } from 'svelte';\nexport function track() { onMount(() => { setInterval(poll, 1000); }); }",
    "import { createEffect } from 'solid-js';\nexport function Clock() { createEffect(() => { setInterval(poll, 1000); }); return null; }",
    "import { Component } from '@angular/core';\n@Component({})\nexport class Clock { timer: unknown; constructor() { this.timer = setInterval(poll, 1000); } }",
    "import { Injectable } from '@angular/core';\n@Injectable({ providedIn: 'root' })\nexport class Poller { timer: unknown; begin() { this.timer = setInterval(poll, 1000); } }",
    "import { Injectable as Service } from '@angular/core';\n@Service({ providedIn: 'root' })\nexport class Poller { timer: unknown; begin() { this.timer = setInterval(poll, 1000); } }",
    "import * as ng from '@angular/core';\n@ng.Injectable({ providedIn: 'platform' })\nexport class Poller { timer: unknown; begin() { this.timer = setInterval(poll, 1000); } }",
  ];
  for (const body of quiet) assert.deepEqual(ruleIds(body + '\nfunction poll() {}\n'), [], body);
});

test('a chained pg checkout without a retained client is left to the performance rule', () => {
  const source = lines(
    "import { Pool } from 'pg';",
    'export async function f(pool: Pool) {',
    "  await (await pool.connect()).query('select 1');",
    '}',
  );
  assert.deepEqual(ruleIds(source), []);
});

test('the fix wraps the work after the acquisition in try/finally', async (context) => {
  const source = lines(
    "import { open } from 'node:fs/promises';",
    'export async function head(path: string) {',
    "  const handle = await open(path, 'r');",
    '  const { size } = await handle.stat();',
    '  return size;',
    '}',
  );
  const fix = await fixedHunks(context, source);
  assert.equal(fix?.requiresReview, true);
  assert.ok(fix?.note);
  const after = (fix?.changes ?? []).map((change) => change.after).join('\n');
  assert.match(after, /try \{/);
  assert.match(after, /\} finally \{\n\s+await handle\.close\(\);\n\s+\}/);
});

test('the fix keeps hoisted helpers visible to calls before or inside the acquisition', async (context) => {
  const source = (before: string, filename: string) =>
    lines(
      "import { open } from 'node:fs/promises';",
      'export async function head(path: string) {',
      before,
      `  const handle = await open(${filename}, 'r');`,
      '  function helper() { return path; }',
      '  await handle.stat();',
      '  helper();',
      '}',
    );
  assert.equal(await fixedHunks(context, source('  helper();', 'path')), undefined);
  assert.equal(await fixedHunks(context, source('', 'helper()')), undefined);
  const safe = source('', 'path');
  assert.deepEqual(ruleIds(safe), ['file-handle-not-closed']);
  await verifyFix({
    pillar: 'reliability',
    ruleId: 'file-handle-not-closed',
    files: { 'main.ts': safe, ...anyNodeModules },
  });
});

test('the fix moves an existing close into finally', async (context) => {
  const source = lines(
    "import { chromium } from 'playwright';",
    'export async function shot() {',
    '  const browser = await chromium.launch();',
    '  const page = await browser.newPage();',
    '  await page.goto("https://a.test");',
    '  await browser.close();',
    '}',
  );
  const fix = await fixedHunks(context, source);
  const after = (fix?.changes ?? []).map((change) => change.after).join('\n');
  assert.equal(after.match(/browser\.close\(\)/g)?.length, 1);
  assert.match(after, /\} finally \{\n\s+await browser\.close\(\);\n\s+\}/);
});

test('the fix uses release() for query runners and disconnect() for a connected browser', async (context) => {
  const runner = lines(
    "import { DataSource } from 'typeorm';",
    'export async function run(source: DataSource) {',
    '  const runner = source.createQueryRunner();',
    '  await runner.connect();',
    '}',
  );
  const runnerFix = await fixedHunks(context, runner);
  assert.match((runnerFix?.changes ?? []).map((change) => change.after).join('\n'), /await runner\.release\(\);/);
  const connected = lines(
    "import puppeteer from 'puppeteer';",
    'export async function run() {',
    '  const browser = await puppeteer.connect({});',
    '  await browser.newPage();',
    '}',
  );
  const connectedFix = await fixedHunks(context, connected);
  assert.match(
    (connectedFix?.changes ?? []).map((change) => change.after).join('\n'),
    /await browser\.disconnect\(\);/,
  );
});

test('no fix is offered where the release cannot move safely, or for intervals', async (context) => {
  const syncRunner = lines(
    "import { DataSource } from 'typeorm';",
    'export function run(source: DataSource) {',
    '  const runner = source.createQueryRunner();',
    '  runner.connect();',
    '}',
  );
  assert.equal(await fixedHunks(context, syncRunner), undefined);
  const twoCloses = lines(
    "import { open } from 'node:fs/promises';",
    'export async function head(path: string, ok: boolean) {',
    '  const handle = await open(path);',
    '  if (ok) { await handle.close(); return; }',
    '  await handle.stat();',
    '  await handle.close();',
    '}',
  );
  assert.equal(await fixedHunks(context, twoCloses), undefined);
});

test('a stale resource finding cannot close a reassigned handle', async (context) => {
  await loadBuilders();
  const file = path.join(tempDirectory(context, 'loadwise-leak-fix-'), 'main.ts');
  const source = lines(
    "import { open } from 'node:fs/promises';",
    'export async function read(file: string) {',
    '  let handle = await open(file);',
    '  await handle.stat();',
    '}',
  );
  const [finding] = scan(source, file);
  assert.ok(finding);
  fs.writeFileSync(file, source);
  assert.ok(buildFix({ ...finding, file }, createFileCache()));
  const reassigned = source.replace('await handle.stat();', 'if (file) handle = await open("replacement");');
  assert.deepEqual(scan(reassigned, file), []);
  fs.writeFileSync(file, reassigned);
  assert.equal(buildFix({ ...finding, file }, createFileCache()), undefined);
  const redeclared = reassigned.replace('let handle', 'var handle').replace('if (file) handle', 'if (file) var handle');
  fs.writeFileSync(file, redeclared);
  assert.equal(buildFix({ ...finding, file }, createFileCache()), undefined);
});

test('a query runner fix does not insert await into a static block or script block', async (context) => {
  const work = 'const runner = source.createQueryRunner(); runner.connect();';
  const declaration = 'declare const source: import("typeorm").DataSource;';
  assert.equal(await fixedHunks(context, lines(declaration, `{ ${work} }`)), undefined);
  const nested = `export async function run() { class App { static { ${work} } } }`;
  assert.equal(await fixedHunks(context, lines(declaration, nested)), undefined);
});

test('no fix is offered when a returned promise would outlive the finally block', async (context) => {
  const returnedCall = lines(
    "import { open } from 'node:fs/promises';",
    'export async function read(path: string) {',
    '  const handle = await open(path);',
    '  return handle.readFile();',
    '}',
  );
  assert.equal(await fixedHunks(context, returnedCall), undefined);
  const variable = returnedCall.replace(
    'return handle.readFile();',
    'const pending = handle.readFile(); return pending;',
  );
  assert.equal(await fixedHunks(context, variable), undefined);
  assert.ok(await fixedHunks(context, variable.replace('return pending;', 'return await pending;')));
  const awaitedCall = returnedCall.replace('return handle', 'return await handle');
  assert.ok(await fixedHunks(context, awaitedCall));
});

test('rel --json reports a leaked file handle with a reviewable fix', (context) => {
  const directory = tempDirectory(context, 'loadwise-leak-cli-');
  fs.writeFileSync(path.join(directory, 'loadwise.config.json'), reviewFirstOptInConfig);
  fs.writeFileSync(
    path.join(directory, 'tsconfig.json'),
    JSON.stringify({
      compilerOptions: { target: 'ES2022', module: 'NodeNext', lib: ['ES2022'], types: [] },
      include: ['*.ts'],
    }),
  );
  fs.writeFileSync(
    path.join(directory, 'reader.ts'),
    lines(
      "import { open } from 'node:fs/promises';",
      'export async function size(file: string) {',
      '  const handle = await open(file);',
      '  const info = await handle.stat();',
      '  return info.size;',
      '}',
    ),
  );
  const run = spawnSync(process.execPath, [bin, 'rel', '--json'], {
    cwd: directory,
    encoding: 'utf8',
    timeout: 120000,
  });
  const report: { findings: Finding[] } = JSON.parse(run.stdout);
  const finding = report.findings.find(({ ruleId }) => ruleId === 'file-handle-not-closed');
  assert.ok(finding, run.stderr);
  assert.equal(finding.line, 3);
  assert.equal(finding.fix?.requiresReview, true);
});

test('interval-not-cleared sees a clearInterval in a function or method written above the timer', () => {
  const hoisted = lines(
    'declare function poll(): void;',
    'export function start() { const timer = setInterval(poll, 1000); return () => stop(timer); }',
    'function stop(handle: unknown) { clearInterval(handle as number); }',
  );
  const closure = lines(
    'declare function poll(): void;',
    'export function run() {',
    '  const stop = () => clearInterval(timer);',
    '  const timer = setInterval(poll, 1000);',
    '  return stop;',
    '}',
  );
  assert.deepEqual(ruleIds(closure), []);
  assert.deepEqual(ruleIds(hoisted), []);
});

test('interval-not-cleared scopes this.timer clearance and unref to the owning class', () => {
  const crossClass = lines(
    'declare function poll(): void;',
    'export class Poller {',
    '  private timer?: ReturnType<typeof setInterval>;',
    '  start() { this.timer = setInterval(poll, 1000); }',
    '}',
    'export class Other {',
    '  private timer?: ReturnType<typeof setInterval>;',
    '  stop() { if (this.timer) clearInterval(this.timer); }',
    '}',
  );
  const sameClass = lines(
    'declare function poll(): void;',
    'export class Poller {',
    '  private timer?: ReturnType<typeof setInterval>;',
    '  start() { this.timer = setInterval(poll, 1000); }',
    '  stop() { if (this.timer) clearInterval(this.timer); }',
    '}',
  );
  const crossFindings = scan(crossClass);
  assert.equal(crossFindings.length, 1);
  assert.equal(crossFindings[0]?.ruleId, 'interval-not-cleared');
  assert.equal(crossFindings[0]?.line, 4);
  assert.equal(crossFindings[0]?.column, 26);
  assert.deepEqual(ruleIds(sameClass), []);
});

test('interval-not-cleared resolves lexical this, inherited and static owners', () => {
  const arrowInObject = lines(
    'declare function poll(): void;',
    'export class Poller {',
    '  private timer?: ReturnType<typeof setInterval>;',
    '  begin() { const actions = { run: () => { this.timer = setInterval(poll, 1000); } }; actions.run(); }',
    '  stop() { if (this.timer) clearInterval(this.timer); }',
    '}',
  );
  const inherited = lines(
    'declare function poll(): void;',
    'class Base {',
    '  protected timer?: ReturnType<typeof setInterval>;',
    '  stop() { if (this.timer) clearInterval(this.timer); }',
    '}',
    'export class Derived extends Base {',
    '  begin() { this.timer = setInterval(poll, 1000); }',
    '}',
  );
  const staticOwner = lines(
    'declare function poll(): void;',
    'export class Poller {',
    '  static timer?: ReturnType<typeof setInterval>;',
    '  static begin() { this.timer = setInterval(poll, 1000); }',
    '  static stop() { if (Poller.timer) clearInterval(Poller.timer); }',
    '}',
  );
  assert.deepEqual(ruleIds(arrowInObject), []);
  assert.deepEqual(ruleIds(inherited), []);
  assert.deepEqual(ruleIds(staticOwner), []);
});

test('interval-not-cleared matches object-method this with the object named receiver', () => {
  const named = lines(
    'declare function poll(): void;',
    'const poller: { timer?: ReturnType<typeof setInterval>; begin(): void; stop(): void } = {',
    '  begin() { this.timer = setInterval(poll, 1000); },',
    '  stop() { if (poller.timer) clearInterval(poller.timer); },',
    '};',
  );
  const separate = lines(
    'declare function poll(): void;',
    'const first: { timer?: ReturnType<typeof setInterval>; begin(): void } = {',
    '  begin() { this.timer = setInterval(poll, 1000); },',
    '};',
    'const second: { timer?: ReturnType<typeof setInterval> } = {};',
    'clearInterval(second.timer);',
  );
  assert.deepEqual(ruleIds(named), []);
  const separateFindings = scan(separate);
  assert.equal(separateFindings.length, 1);
  assert.equal(separateFindings[0]?.ruleId, 'interval-not-cleared');
  assert.equal(separateFindings[0]?.line, 3);
  assert.equal(separateFindings[0]?.column, 26);
});

test('interval-not-cleared stays active for type-only framework imports', () => {
  const wholeTypeImport = lines(
    "import type { ReactNode } from 'react';",
    'declare function poll(): void;',
    'export class Service {',
    '  private timer?: ReturnType<typeof setInterval>;',
    '  start(): ReactNode { this.timer = setInterval(poll, 1000); return null; }',
    '}',
  );
  const inlineTypeImport = lines(
    "import { type ReactNode } from 'react';",
    'declare function poll(): void;',
    'export class Service {',
    '  private timer?: ReturnType<typeof setInterval>;',
    '  start(): ReactNode { this.timer = setInterval(poll, 1000); return null; }',
    '}',
  );
  const runtimeLifecycle = lines(
    "import { Component } from 'react';",
    'declare function poll(): void;',
    'export class Widget extends Component {',
    '  componentDidMount() { setInterval(poll, 1000); }',
    '}',
  );
  const emptyImport = lines(
    "import {} from 'react';",
    'declare function poll(): void;',
    'export class Service {',
    '  private timer?: ReturnType<typeof setInterval>;',
    '  start() { this.timer = setInterval(poll, 1000); }',
    '}',
  );
  for (const source of [wholeTypeImport, inlineTypeImport]) {
    const [finding, ...rest] = scan(source);
    assert.equal(rest.length, 0);
    assert.equal(finding.ruleId, 'interval-not-cleared');
    assert.equal(finding.line, 5);
    assert.equal(finding.column, 37);
  }
  assert.deepEqual(ruleIds(runtimeLifecycle), []);
  assert.deepEqual(ruleIds(emptyImport), []);
});

function checkPoolCleanupPaths({
  safe,
  leaking,
  placement = 'direct',
}: {
  safe: readonly string[];
  leaking: readonly string[];
  placement?: 'direct' | 'acquire-in-finally' | 'cleanup-in-finally';
}): void {
  const specimen = (body: string) =>
    lines(
      "import type { Pool } from 'pg';",
      'async function run(pool: Pool, skip: boolean, other: boolean, audit: () => Promise<void>, maybeAudit: () => Promise<void> | void) {',
      placement === 'acquire-in-finally' ? '' : 'const connection = await pool.connect();',
      placement === 'direct' ? body : 'try {} finally { ' + body + ' }',
      '}',
    );
  for (const body of safe) assert.deepEqual(ruleIds(specimen(body)), [], body);
  for (const body of leaking) assert.deepEqual(ruleIds(specimen(body)), ['db-pool-client-not-released'], body);
}

test('finally coverage detects early exits and conditional releases for local resources', () => {
  const source = lines(
    "import { open } from 'node:fs/promises';",
    "import { DataSource } from 'typeorm';",
    "import puppeteer from 'puppeteer';",
    'export async function read(skip: boolean) {',
    '  const file = await open("data");',
    '  if (skip) return;',
    '  try { await file.stat(); } finally { await file.close(); }',
    '}',
    'export async function connect(db: DataSource, skip: boolean) {',
    '  const runner = db.createQueryRunner();',
    '  if (skip) throw new Error();',
    '  try { await runner.connect(); } finally { await runner.release(); }',
    '}',
    'export async function browse(skip: boolean) {',
    '  const browser = await puppeteer.launch();',
    '  try { await browser.newPage(); } finally { if (!skip) await browser.close(); }',
    '}',
    'export async function safe(skip: boolean) {',
    '  const file = await open("data");',
    '  try { if (skip) return; await file.stat(); } finally { await file.close(); }',
    '}',
  );
  const findings = scan(source);
  assert.deepEqual(
    findings.map(({ ruleId }) => ruleId),
    ['file-handle-not-closed', 'query-runner-not-released', 'browser-not-closed'],
  );
  assert.ok(findings.every(({ message }) => message.includes('bypass')));
});

test('a direct release inside a dynamic loop may be skipped', () => {
  checkPoolCleanupPaths({
    placement: 'direct',
    safe: ['for (;;) { connection.release(); break; }'],
    leaking: ['while (skip) connection.release();', 'for (const item of items) connection.release();'],
  });
});

test('finally releases in loops need a guaranteed first iteration', () => {
  checkPoolCleanupPaths({
    placement: 'cleanup-in-finally',
    leaking: [
      'while (skip) connection.release();',
      'for (; skip;) connection.release();',
      'for (const item of items) connection.release();',
      'for (const key in options) connection.release();',
      'for (const item of [...items]) connection.release();',
    ],
    safe: [
      'for (;;) { connection.release(); break; }',
      'while (true) { connection.release(); break; }',
      'for (const item of [1, ...items]) connection.release();',
      'for (const key in { first: true }) connection.release();',
    ],
  });
});

test('finally checks for interruptions only after a pool checkout is acquired', () => {
  checkPoolCleanupPaths({
    placement: 'acquire-in-finally',
    safe: [
      'var connection = await pool.connect(); connection.release();',
      'await audit(); var connection = await pool.connect(); connection.release();',
    ],
    leaking: [
      'var connection = await pool.connect(); await audit(); connection.release();',
      'var connection = await pool.connect(); const audited = await audit(); connection.release();',
    ],
  });
});

test('finally recognizes adjacent complementary releases for a stable parameter', () => {
  checkPoolCleanupPaths({
    placement: 'cleanup-in-finally',
    safe: [
      'if (skip) connection.release(); if (!skip) connection.release();',
      'if (!skip) { connection.release(); } if ((skip)) { connection.release(); }',
    ],
    leaking: [
      'if (skip) connection.release();',
      'if (skip) connection.release(); if (!other) connection.release();',
      'if (skip) connection.release(); skip = true; if (!skip) connection.release();',
      'if (skip) { await audit(); connection.release(); } if (!skip) connection.release();',
      'if (skip) connection.release((() => { throw new Error("aborted"); })()); if (!skip) connection.release();',
    ],
  });
});

test('finally recognizes parenthesized returning releases with no bypass', () => {
  const inReturn = (release: string) => `try {} finally { if (skip) return ${release}; connection.release(); }`;
  checkPoolCleanupPaths({
    safe: ['connection.release()', '(connection.release())', '(await (connection.release()))'].map(inReturn),
    leaking: ['(connection.release?.())', '(connection.release((() => { throw new Error("aborted"); })()))'].map(
      inReturn,
    ),
  });
});

test('finally tracks releases and abrupt exits through bounded nested statements', () => {
  checkPoolCleanupPaths({
    placement: 'cleanup-in-finally',
    safe: [
      'try { await audit(); connection.release(); } catch { connection.release(); }',
      'if (skip) { { connection.release(); } return; } connection.release();',
      'try { return; } finally { connection.release(); }',
    ],
    leaking: [
      'try { return; } finally {} connection.release();',
      'try { if (skip) return; await audit(); connection.release(); } catch { connection.release(); }',
      'try { await audit(); connection.release(); } catch { if (skip) connection.release(); }',
      'if (skip) { { if (Math.random()) connection.release(); } return; } connection.release();',
      'if (skip) { { connection.release((() => { throw new Error("aborted"); })()); } return; } connection.release();',
      'try { await audit(); connection.release(); } catch { connection.release?.(); }',
    ],
  });
});

test('finally distinguishes safe numbers from potentially rejecting awaits', () => {
  const beforeRelease = (body: string) => `try {} finally { ${body} connection.release(); }`;
  checkPoolCleanupPaths({
    safe: ['await Promise.resolve(-1);', 'if (await Promise.resolve(-1)) {}'].map(beforeRelease),
    leaking: ['if (await audit()) {}', 'const result = await maybeAudit();'].map(beforeRelease),
  });
});

test('an owned checkout makes direct truthiness and early falsy guards harmless', () => {
  checkPoolCleanupPaths({
    safe: [
      'connection && connection.release();',
      'try {} finally { if (!connection) return; connection.release(); }',
      'try {} finally { if (skip) return connection.release(true); connection.release(); }',
    ],
    leaking: [
      'connection && await audit(); connection.release();',
      'try {} finally { if (!skip) return; connection.release(); }',
      'try {} finally { if (skip) return connection.release((() => { throw new Error("aborted"); })()); connection.release(); }',
    ],
  });
});

test('stale release fixes cannot close escaped or still busy handles', async (context) => {
  await loadBuilders();
  const file = path.join(tempDirectory(context, 'loadwise-leak-fix-'), 'main.ts');
  const source = lines(
    "import { open } from 'node:fs/promises';",
    'export async function read(path:string){',
    '  const handle = await open(path);',
    '  await handle.stat();',
    '}',
  );
  const [finding] = scan(source, file);
  assert.ok(finding);
  for (const use of ['return handle;', 'return () => handle.stat();', 'defer(handle);', 'handle.stat();']) {
    fs.writeFileSync(file, source.replace('await handle.stat();', use));
    assert.equal(buildFix({ ...finding, file }, createFileCache()), undefined, use);
  }
});

test('a jump out of the owning loop and a partial switch can skip cleanup', () => {
  const scanBody = (body: string) =>
    ruleIds(
      "import { open } from 'node:fs/promises'; export async function read(paths:string[]){ for (const path of paths) { const file=await open(path); " +
        body +
        ' } }',
    );
  for (const exit of ['continue', 'break'])
    assert.deepEqual(scanBody('if (!path) ' + exit + '; await file.close();'), ['file-handle-not-closed']);
  assert.deepEqual(scanBody("switch(path){case 'case': await file.close(); break;}"), ['file-handle-not-closed']);
  assert.deepEqual(scanBody('const stream=file.createReadStream({autoClose:false});'), ['file-handle-not-closed']);
  assert.deepEqual(scanBody('while(false){break;} await file.close();'), []);
});
