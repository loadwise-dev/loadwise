import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import ts from 'typescript';
import { analyzeSources, reliabilityAnalyzer } from '../../lib/performance/projects.js';
import { checkSwallowedErrors } from '../../lib/reliability/swallowed-errors.js';
import { withProgram } from '../performance/helpers.js';
import { tempDirectory } from '../shared/temp-project.js';

test('an observer can forward the original promise directly or through a race', () => {
  const source = (body: string) => `async function run(work: Promise<string>, other: Promise<string>) {
    work.catch(() => {});
    ${body}
  }`;
  assert.deepEqual(typedCheck(source('return work;')), []);
  assert.deepEqual(typedCheck(source('try { return await Promise.race([work, other]); } finally {}')), []);
  assert.equal(typedCheck(source('return other;')).length, 1);
  assert.equal(typedCheck(source('return Promise.race([other]);')).length, 1);
});

test('a thrown missing-result error rejects a failed assignment to an uninitialized variable', () => {
  const source = `async function read() {
    let result;
    try { result = await load(); } catch {}
    if (result === undefined) { throw new Error('Unavailable'); }
  }`;
  assert.deepEqual(typedCheck(source), []);
  assert.equal(
    typedCheck(
      source
        .replace('let result;', 'let result = oldValue;')
        .replace('result = await load();', 'save(); result = await load();'),
    ).length,
    1,
  );
  assert.equal(typedCheck(source.replace('result ===', 'other ===')).length, 1);
});

test('cache key projection and response detail extraction preserve a meaningful fallback', () => {
  const cache = `async function remove() {
    try { await this.cacheService.deleteMany(keys.map(key => key.id)); }
    catch (error) { console.warn(error); }
    return this.database.remove(keys);
  }`;
  assert.deepEqual(typedCheck(cache), []);
  assert.equal(typedCheck(cache.replace('key.id', 'save(key)')).length, 1);
  const response = `async function reject(response: Response) {
    let reason = 'Unavailable';
    try { const details = await response.json(); reason = details.message; } catch {}
    return reason;
  }`;
  assert.deepEqual(typedCheck(response), []);
  assert.equal(typedCheck(response.replace(" = 'Unavailable'", '')).length, 1);
});

test('cleanup, explained warmups and animation completion observers retain review notes', () => {
  const source = `async function run(client: {close(): Promise<void>}, element: any, work: () => Promise<void>) {
    Promise.resolve(client.close()).catch(() => {});
    try { void work().catch(() => {}); } catch { /* optional warmup */ }
    const animation = element.animate();
    void animation.finished.then(() => {}).catch(() => {});
    Promise.resolve(work()).catch(() => {});
    void work().catch(() => {});
  }`;
  const findings = typedCheck(source);
  assert.deepEqual(
    findings.map(({ contextualReason }) => !!contextualReason),
    [true, true, true, false, false],
  );
});

test('logs of secondary failures remain contextual only with a matching operation', () => {
  const display = `function present(result: unknown) {
    try { const table = buildReport(result); console.log(table?.toString()); }
    catch { console.error('Error displaying results'); }
    cleanup();
  }`;
  const invalidation = `async function run(keys: string[]) {
    const result = await save();
    try {
      const cache = getCache();
      await Promise.allSettled(keys.map(key => cache.del(key)));
    } catch (error) { console.warn('Cache invalidation failed', error); }
    return result;
  }`;
  const register = `async function start() {
    const {register} = await import('node:module');
    try { register('@scope/runtime/esm', url); }
    catch { console.error('Please install @scope/runtime'); }
    await boot();
  }`;
  for (const source of [display, invalidation, register]) assert.ok(typedCheck(source)[0].contextualReason);
  assert.ok(check(register, 'bin.js')[0].contextualReason);
  for (const source of [
    register.replace('const {register}', 'let {register}'),
    register.replace('node:module', './custom'),
    register.replace('try { register', 'prepare(); try { register'),
  ])
    assert.equal(check(source, 'bin.js')[0].contextualReason, undefined);
  for (const source of [
    display.replace('buildReport', 'persist'),
    display.replace('buildReport(result)', 'buildReport(save(result))'),
    display.replace('console.log', 'store.log'),
    invalidation.replace('cache.del', 'cache.write'),
    invalidation.replace('cache.del', 'database.delete'),
    invalidation.replace('return result', 'return true'),
    register.replace('node:module', './custom'),
    register.replace('install @scope/runtime', 'install different'),
  ])
    assert.equal(typedCheck(source)[0].contextualReason, undefined);
});

test('a settlement timeout checks completion while other callbacks still report failures', () => {
  const source = `async function settledBeforeDeadline(work: Promise<void>) {
    try { await withTimeout(work.catch(() => {}), 100); return true; }
    catch { return false; }
  }`;
  assert.ok(typedCheck(source)[0].contextualReason);
  assert.equal(typedCheck(source.replace('settledBeforeDeadline', 'processJob'))[0].contextualReason, undefined);
  assert.equal(typedCheck(source.replace('withTimeout', 'submit'))[0].contextualReason, undefined);
});

test('promise catches report concise logging but respect cleanup and explained fallbacks', () => {
  const source = (body: string) => `async function run(p: Promise<void>) {\n${body}\n}`;
  assert.equal(check(source('await p.catch(error => console.error(error));')).length, 1);
  assert.equal(check(source('return p.catch(() => {});')).length, 1);
  for (const body of [
    'try { await work(); } finally { await p.catch(() => {}); }',
    'try { await work(); } catch { await p.catch(() => {}); throw error; }',
    '// Optional telemetry, ignore failures\nawait p.catch(() => {});',
    'await p.catch(error => console.warn("falling back to defaults", error));',
    'await p.catch(error => /* ignore */ console.warn(error));',
    'await p.catch(error => save(error));',
    'return p.then(() => undefined).catch(error => logger.warn("audit sink offline", error));',
    'return p.catch(() => null);',
  ])
    assert.deepEqual(check(source(body)), [], body);
});

test('a void helper attaching a logger to its promise parameter leaves that promise rejected for the caller', () => {
  const helper = (body: string) => `const observe = <T>(pending: Promise<T>): void => { ${body} };`;
  const log = 'pending.catch(error => console.error(error));';
  assert.deepEqual(check(helper(log)), []);
  assert.deepEqual(check(helper('pending.catch(error => logger.error(`failed: ${error}`, error?.stack));')), []);
  for (const body of [
    'pending.catch(() => {});',
    'pending.catch(() => console.error("failed"));',
    'fetch(url).catch(error => console.error(error));',
    'pending.then(save).catch(error => console.error(error));',
    log + 'markSuccessful();',
  ])
    assert.equal(check(helper(body)).length, 1, body);
});

function check(source: string, file = 'src/example.ts') {
  return checkSwallowedErrors(ts.createSourceFile(file, source, ts.ScriptTarget.Latest, true), file);
}

function typedCheck(source: string) {
  return withProgram(source, {}, (program, file) =>
    checkSwallowedErrors(file, 'src/example.ts', false, program.getTypeChecker()),
  );
}

test('terminal background loggers report the rejection without turning it into a success result', () => {
  const scan = (body: string, parameters = '') =>
    typedCheck(`
    declare function recordAudit(): Promise<void>;
    async function run(${parameters}) { ${body} }
  `);
  const log = "recordAudit().catch(error => logger.error('audit failed', error));";
  assert.deepEqual(scan('await closeAccount(); void ' + log), []);
  assert.deepEqual(scan('setTimeout(() => { ' + log + ' }, 1000);'), []);
  for (const body of [
    'void recordAudit().catch(() => {});',
    'void recordAudit().catch(error => logger.error("audit failed"));',
    'void ' + log + ' markSuccessful();',
    'await ' + log,
    'setTimeout(() => { ' + log + ' markSuccessful(); }, 1000);',
    'setTimeout(() => { recordAudit().catch(() => {}); }, 1000);',
  ])
    assert.equal(scan(body).length, 1, body);
  assert.equal(scan('setTimeout(() => { ' + log + ' }, 1000);', 'setTimeout: Function').length, 1);
});

test('cache expiration timestamps do not mask unrelated synchronous failures', () => {
  const source = `async function run() {
    try {
      await setCacheValue(key, value);
      await setCacheValue(expiration, { exp: Date.now() + ttl });
    } catch (err) { logger.warn(err); }
    done();
  }`;
  assert.deepEqual(typedCheck(source), []);
  assert.equal(typedCheck(source.replace('Date.now()', 'computeExpiry()')).length, 1);
  assert.equal(typedCheck(source.replace('run()', 'run(Date: { now(): number })')).length, 1);
});

test('awaited catches followed by a failure response distinguish successful fallthrough', () => {
  const source = (guard: string) => `async function get(p: Promise<string>) {
    const file = await p.catch(error => { console.error(error); });
    ${guard}
    return success();
  }`;
  for (const guard of [
    'if (!file) return false;',
    'if (!file) { return Response.json({ error: "missing" }, { status: 404 }); }',
    'if (!file) throw new Error("missing");',
  ])
    assert.deepEqual(check(source(guard)), [], guard);
  for (const guard of [
    'if (!other) return false;',
    'if (file) return false;',
    'if (!file) return true;',
    'if (!file) return Response.json({}, { status: 200 });',
    'if (!file) return Response.json({}, { status: 404, ...options });',
    'commit(); if (!file) return false;',
  ])
    assert.equal(check(source(guard)).length, 1, guard);
  assert.deepEqual(check(source('if (!file) return false;').replace('console.error(error);', '')), []);
});

test('a documented rejection observer preserves a separately awaited promise', () => {
  const source = `class Task {
    complete = Promise.reject();
    init() {
      // Suppress unhandled rejection warning
      this.complete.catch(() => {});
    }
    async wait() { await this.complete; }
  }`;
  assert.deepEqual(typedCheck(source), []);
  assert.equal(typedCheck(source.replace('await this.complete;', '')).length, 1);
  assert.equal(typedCheck(source.replace('this.complete.catch', 'this.complete = this.complete.catch')).length, 1);
});

test('promise handlers distinguish explained background work and cleanup from unexplained failures', () => {
  const source = (body: string) => `function run(p: Promise<void>) {\n${body}\n}`;
  for (const body of [
    '// Fire-and-forget: refresh usage without blocking the response\np.catch(error => console.error(error));',
    'p.catch(error => { logger.error(error, "Deferred the cleanup to the drain job"); });',
    'p.then(done,\n// The span logs a failure.\n() => {});',
    'p\n// The caller hears of any failure.\n.catch(() => {});',
    'p.finally(() => file.cleanup().catch(error => { logger.warn(error); }));',
  ])
    assert.deepEqual(typedCheck('declare const file: { cleanup(): Promise<void> };\n' + source(body)), [], body);
  for (const body of [
    '// Background work\np.catch(error => console.error(error));',
    'p.then(done,\n// Audit\n() => {});',
    'p.finally(() => p.catch(error => { logger.warn(error); }));',
  ])
    assert.equal(check(source(body)).length, 1, body);
});

test('an empty catch block is reported at the catch clause', () => {
  const findings = check('async function save() {\n  try {\n    await write();\n  } catch {}\n}');
  assert.deepEqual(
    findings.map(({ line, column, ruleId }) => [line, column, ruleId]),
    [[4, 5, 'swallowed-error']],
  );
  assert.match(findings[0].message, /empty/);
});

test('a parse that follows awaited work is still reported when the fallback hides its failure', () => {
  const pureParse = check(
    'function read(raw: string) {\n  try {\n    return JSON.parse(raw);\n  } catch {}\n  return {};\n}',
  );
  assert.equal(pureParse.length, 0);
  const withFetch = check(
    'async function load(u: string) {\n  try {\n    const r = await fetch(u);\n    return JSON.parse(await r.text());\n  } catch {}\n  return compute(u);\n}',
  );
  assert.deepEqual(
    withFetch.map(({ ruleId }) => ruleId),
    ['swallowed-error'],
  );
});

test('a catch that only logs is reported when the code carries on afterwards', () => {
  const sources = [
    'function run() { try { work(); } catch (error) { console.error(error); } done(); }',
    'function run() { try { work(); } catch (error) { this.logger.warn("failed", error); } done(); }',
    'function run(items) { for (const item of items) { try { work(item); } catch (error) { logger.error(error); } total += 1; } }',
  ];
  for (const source of sources) {
    const findings = check(source);
    assert.equal(findings.length, 1, source);
    assert.match(findings[0].message, /only logs/);
  }
});

test('a logging catch that ends its block, such as a per-item log in a loop, is not reported', () => {
  assert.deepEqual(check('function run() { try { work(); } catch (error) { console.error(error); } }'), []);
  assert.deepEqual(
    check(
      'function run(items) { for (const item of items) { try { work(item); } catch (error) { logger.error(error); } } }',
    ),
    [],
  );
});

test('a catch that explains itself with a comment is accepted', () => {
  assert.deepEqual(check('try { work(); } catch {\n  // The cache is optional.\n}\nnext();'), []);
  assert.deepEqual(check('try { work(); } catch { /* optional */ }\nnext();'), []);
  assert.deepEqual(check('try { work(); } catch (error) { console.warn(error); // best effort\n}\nnext();'), []);
});

test('a catch that rethrows, returns or records a failure is accepted', () => {
  const bodies = ['throw error;', 'return { error };', 'status = "failed";', 'console.error(error); throw error;'];
  for (const body of bodies) {
    assert.deepEqual(check(`function run() { try { work(); } catch (error) { ${body} } next(); }`), [], body);
  }
});

test('optional dependency probes and cleanup paths are accepted', () => {
  const sources = [
    'let native; try { native = require("optional-native"); } catch {}\nuse(native);',
    'async function load() { try { await import("optional"); } catch {} next(); }',
    'async function run() { try { await work(); } finally { try { await connection.close(); } catch {} } }',
    'async function run() { try { await work(); } catch (error) { try { await undo(); } catch {} throw error; } }',
    'async function run() { try { await socket.destroy(); } catch {} next(); }',
  ];
  for (const source of sources) assert.deepEqual(check(source), [], source);
});

test('test files are not checked', () => {
  assert.deepEqual(check('try { work(); } catch {}', 'src/example.spec.ts'), []);
});

test('checks error handling in a production Playwright browser pool', () => {
  const file = 'src/playwright-browser-pool.ts';
  const source = [
    'import { chromium } from "playwright";',
    'export async function launchBrowser() {',
    '  try {',
    '    return await chromium.launch();',
    '  } catch {}',
    '}',
  ].join('\n');
  assert.deepEqual(
    check(source, file).map(({ ruleId }) => ruleId),
    ['swallowed-error'],
  );
});

const emptyCatch = 'function run() {\n  try {\n    work();\n  } catch {}\n}\n';

// Each entry is a file path inside the project; configs lists the tsconfig folders, each including `src`.
function reportedFiles(context: TestContext, files: string[], configFolders: string[] = ['.']): string[] {
  const directory = tempDirectory(context, 'loadwise-standalone-');
  fs.mkdirSync(path.join(directory, '.git'));
  for (const folder of configFolders) {
    fs.mkdirSync(path.join(directory, folder, 'src'), { recursive: true });
    fs.writeFileSync(path.join(directory, folder, 'tsconfig.json'), '{"compilerOptions":{},"include":["src"]}');
  }
  for (const file of files) {
    fs.mkdirSync(path.dirname(path.join(directory, file)), { recursive: true });
    fs.writeFileSync(path.join(directory, file), emptyCatch);
  }
  const { findings } = analyzeSources({
    project: configFolders.map((folder) => path.join(directory, folder, 'tsconfig.json')),
    files: [],
    analyzers: [reliabilityAnalyzer],
  });
  return findings
    .filter((finding) => finding.ruleId === 'swallowed-error')
    .map((finding) => path.relative(directory, path.resolve(finding.file ?? '')).replaceAll('\\', '/'))
    .sort();
}

test('a JavaScript file outside the tsconfig include is checked once beside the program files', (context) => {
  assert.deepEqual(reportedFiles(context, ['src/main.ts', 'scripts/build.js']), ['scripts/build.js', 'src/main.ts']);
});

test('a script outside two tsconfig programs is reported exactly once', (context) => {
  assert.deepEqual(reportedFiles(context, ['a/src/one.ts', 'b/src/two.ts', 'tools/release.js'], ['a', 'b']), [
    'a/src/one.ts',
    'b/src/two.ts',
    'tools/release.js',
  ]);
});

test('standalone files with a finding at the same line and column are all reported', (context) => {
  assert.deepEqual(reportedFiles(context, ['src/main.ts', 'scripts/one.js', 'scripts/two.js']), [
    'scripts/one.js',
    'scripts/two.js',
    'src/main.ts',
  ]);
});

test('empty catches can leave a distinct fallback path', () => {
  const sources = [
    'function pick(): string | undefined { try { return readName(); } catch {} }',
    'async function pick(): Promise<string | undefined> { try { return await readName(); } catch {} }',
  ];
  for (const source of sources) assert.deepEqual(check(source), [], source);
});

test('empty catches still report when a success path can silently continue', () => {
  const sources = [
    'function pick() { try { return readName(); } catch {} }',
    'function pick(): string { try { return readName(); } catch {} }',
    'function pick(): string | undefined { try { save(); return undefined; } catch {} }',
    'function pick(): string | undefined { try { if (matches()) return readName(); } catch {} }',
    'function pick(items) { for (const item of items) { try { select(item); break; } catch {} markSuccess(); } }',
    'function route(response) { try { if (matches()) return send(response); } catch {} response.statusCode = 200; }',
    'function route(state) { try { if (skip()) return; save(); } catch {} state.statusCode = 500; finish(); }',
    'function pick(items) { for (const item of items) { try { select(item); break; } catch {} } markSuccess(); }',
    'function pick(items) { for (const item of items) { try { return readName(item); } catch {} } markSuccess(); }',
    'function route(response) { try { save(); } catch {} response.statusCode = 404; }',
  ];
  for (const source of sources)
    assert.deepEqual(
      check(source).map(({ ruleId }) => ruleId),
      ['swallowed-error'],
      source,
    );
});

test('section headings above try do not excuse empty catches and empty Promise.catch callbacks are flagged', () => {
  const sectionHeading = [
    'function saveInvoice() {',
    '  // Save invoice',
    '  try { writeInvoice(); } catch {}',
    '}',
  ].join('\n');
  assert.deepEqual(
    check(sectionHeading).map(({ ruleId, line, column }) => ({ ruleId, line, column })),
    [{ ruleId: 'swallowed-error', line: 3, column: 27 }],
  );

  const explained = [
    'function saveCache() {',
    '  // Optional cache write; ignore failures',
    '  try { writeCache(); } catch {}',
    '}',
    'function continueTelemetry() {',
    '  // Continue without telemetry if sending fails.',
    '  try { sendTelemetry(); } catch {}',
    '  doWork();',
    '}',
    'function loadSettings() {',
    '  // Use defaults when the settings file is missing.',
    '  try { return readSettings(); } catch {}',
    '  return builtInSettings;',
    '}',
    'function loadFallbackSettings() {',
    '  // Fall back to built-in settings.',
    '  try { return readSettings(); } catch {}',
    '  return builtInSettings;',
    '}',
  ].join('\n');
  assert.deepEqual(check(explained), []);

  assert.deepEqual(
    check('function run(p: Promise<void>) { return p.catch(() => {}); }').map(({ ruleId, line, column }) => ({
      ruleId,
      line,
      column,
    })),
    [{ ruleId: 'swallowed-error', line: 1, column: 49 }],
  );
  assert.deepEqual(check('function run(p: Promise<string>) { return p.catch(() => "fallback"); }'), []);
  assert.deepEqual(check('function run(p: Promise<void>) { return p.catch((e) => { throw e; }); }'), []);
  assert.deepEqual(
    check('function custom(registry: { catch(fn: () => void): void }) { registry.catch(() => {}); }'),
    [],
  );
  assert.deepEqual(
    check(
      "function recordStatus(pending: Promise<void>) { const log = new Map<string, unknown>(); return pending.catch((error) => { log.set('failure', error); }); }",
    ),
    [],
  );
});

test('promise rejection callbacks respect shadowing and trailing explanations', () => {
  const scan = (body: string) => check('function run(p: Promise<void>) { ' + body + ' }');
  assert.equal(scan('p.then(save, () => {});').length, 1);
  assert.equal(scan('p.catch(err => console.error(err) /* optional */);').length, 0);
  assert.equal(scan('{ const p = registry; p.catch(() => {}); }').length, 0);
  assert.equal(scan('function inner(p: Registry){p.catch(() => {});}').length, 0);
  assert.equal(scan('try { save(); await cache.set(key,value); } catch {}').length, 1);
});

test('browser storage access that fails in private mode is not a swallowed error', () => {
  const source = `function save(key: string, value: string) {
    try { localStorage.setItem(key, String(value)); } catch (error) { console.error(error); }
    notify();
  }`;
  assert.deepEqual(typedCheck(source), []);
  assert.deepEqual(check('function clear() { try { sessionStorage.removeItem("a"); } catch {} }'), []);
  assert.equal(typedCheck(source.replace('localStorage.setItem(key', 'sync(key); localStorage.setItem(key')).length, 1);
  assert.equal(typedCheck(source.replace('localStorage.', 'store.')).length, 1);
  assert.equal(
    typedCheck('function save(localStorage: Store) { try { localStorage.setItem("a", "b"); } catch {} }').length,
    1,
  );
});

test('a success exit followed by code is a deliberate fallback path', () => {
  const source = `function decode(cursor: string) {
    if (cursor) {
      try { return { parts: JSON.parse(cursor) }; } catch {}
    }
    return { parts: [] };
  }
  function pick(items: string[]) {
    for (const item of items) {
      try { const parsed = JSON.parse(item); use(parsed); continue; } catch {}
      fallback(item);
    }
  }`;
  // `use(parsed)` consumes the parsed value, which nothing proves is part of the parse, so it is contextual.
  const [consumed, ...others] = check(source);
  assert.equal(others.length, 0);
  assert.match(consumed.contextualReason ?? '', /uses the parsed value/);
  assert.equal(check(source.replace('use(parsed);', '')).length, 0);
  assert.equal(check(source.replace('return { parts: [] };', '')).length, 2);
  assert.equal(check('function run() { try { save(); } catch {} return 1; }').length, 1);
  assert.equal(check('function run() { try { return; } catch {} return 1; }').length, 1);
});

test('a parse failure leaves the declared variable in place but not a mutated property', () => {
  const source = `function show(value: string) {
    let path = value;
    try { const url = new URL(value); path = url.pathname; } catch {}
    return path;
  }`;
  assert.deepEqual(check(source), []);
  assert.equal(check(source.replace('let path', 'const path')).length, 1);
  assert.equal(check(source.replace('const url = new URL(value);', 'save(); const url = new URL(value);')).length, 1);
  assert.equal(
    check('function fix(body: any) { try { body.acl = JSON.parse(body.acl); } catch {} other(); }').length,
    1,
  );
  assert.equal(check(source.replace('new URL(value)', 'await load(value)')).length, 1);
});

test('a success flag consumed after the try records the failure', () => {
  const source = `async function run(work: () => Promise<void>) {
    let success = false;
    try { await work(); success = true; } catch (err) { console.error(err); }
    record(success);
  }`;
  assert.deepEqual(check(source), []);
  assert.equal(check(source.replace('record(success);', 'record(true);')).length, 1);
  assert.equal(check(source.replace('success = false', 'success = true')).length, 1);
});

test('only a recognised logger call makes a detached handler a contextual swallow', () => {
  const source = (call: string) => `declare function notify(): Promise<void>;
  async function run() {
    notify().catch(err => ${call});
    return 1;
  }`;
  assert.ok(typedCheck(source("logger.error('Cannot notify.', { err })"))[0].contextualReason);
  assert.ok(typedCheck(source('log.warn({ err })'))[0].contextualReason);
  // A handler that is not a logging call is not classified as a swallow, so it is never reached as logged.
  assert.deepEqual(typedCheck(source('queue.push({ err })')), []);
});

test('releasing a resource ignores rejection, a detached logged task stays contextual', () => {
  const source = `declare const reader: { cancel(): Promise<void> };
  declare function notify(): Promise<void>;
  async function run() {
    await reader.cancel().catch(() => {});
    notify().catch(err => logger.error('Cannot notify.', { err }));
    return 1;
  }`;
  const findings = typedCheck(source);
  assert.equal(findings.length, 1);
  assert.ok(findings[0].contextualReason);
  assert.equal(typedCheck(source.replace('reader.cancel()', 'reader.cancel(1)')).length, 2);
  // Cancelling a subscription is a business operation, not the release of a stream.
  assert.equal(typedCheck(source.replaceAll('reader', 'subscription')).length, 2);
  const typedStream = source
    .replace('declare const reader: { cancel(): Promise<void> };', 'declare const body: ReadableStreamDefaultReader;')
    .replace('reader.cancel()', 'body.cancel()');
  assert.equal(typedCheck(typedStream).length, 1);
  assert.equal(
    typedCheck(source.replace('reader.cancel()', 'reader.save()').replace('cancel(): ', 'save(): ')).length,
    2,
  );
});

test('a parser fallback needs an initialized value and no unrelated call in the try', () => {
  const uninitialized = `function show(raw: string) {
    let user;
    try { user = JSON.parse(raw); } catch {}
    return user.name;
  }`;
  assert.equal(check(uninitialized).length, 1);
  assert.deepEqual(check(uninitialized.replace('let user;', 'let user = { name: "" };')), []);
  const sideEffect = `function read(raw: string) {
    try { save(); return JSON.parse(raw); } catch {}
    return { empty: true };
  }`;
  assert.equal(check(sideEffect).length, 1);
  assert.deepEqual(check(sideEffect.replace('save(); ', '')), []);
  assert.deepEqual(check(sideEffect.replace('JSON.parse(raw)', 'JSON.parse(raw.trim())').replace('save(); ', '')), []);
});

test('a parser fallback needs the assigned value to come from the parser', () => {
  const source = (write: string) => `function read(raw: string) {
    let path = '/';
    let ready = false;
    try { JSON.parse(raw); ${write} } catch {}
    return path;
  }`;
  assert.equal(check(source('ready = true;')).length, 1);
  assert.deepEqual(check(source('').replace('JSON.parse(raw);', 'path = new URL(raw).pathname;')), []);
});

test('a success flag read in a nested scope is not the flag the try set', () => {
  const source = (after: string) => `async function run() {
    let ok = false;
    try { await charge(); ok = true; } catch {}
    ${after}
  }`;
  assert.equal(typedCheck(source('const later = (ok: boolean) => ok; return later;')).length, 1);
  assert.deepEqual(typedCheck(source('return report(ok);')), []);
});

test('a window or globalThis binding that is not the browser global does not make storage optional', () => {
  const source = (host: string) => `function save(value: string) {
    ${host}
    try { window.localStorage.setItem('k', value); } catch {}
  }`;
  assert.deepEqual(typedCheck(source('')), []);
  assert.equal(typedCheck(source('const window = { localStorage: sink };')).length, 1);
});

test('a success flag counts only when its value is read before being overwritten', () => {
  const source = (after: string) => `async function run() {
    let ok = false;
    try { await charge(); ok = true; } catch {}
    ${after}
  }`;
  assert.equal(check(source('return { ok: true };')).length, 1);
  assert.equal(check(source('ok = true; return ok;')).length, 1);
  assert.deepEqual(check(source('return { ok };')), []);
  assert.deepEqual(check(source('return { done: ok };')), []);
});

test('exemptions that rest on a guess stay as contextual findings', () => {
  const contextualReasons = (source: string) => typedCheck(source).map((finding) => finding.contextualReason);
  const storage = (body: string) => `function save(key: string, value: string, settings: object) { let ready = false;
    try { ${body} } catch {} }`;
  assert.deepEqual(contextualReasons(storage('localStorage.setItem(key, String(value));')), []);
  assert.match(
    contextualReasons(storage('localStorage.setItem(key, JSON.stringify(settings));'))[0] ?? '',
    /can throw/,
  );
  assert.match(contextualReasons(storage('localStorage.setItem(key, value); ready = true;'))[0] ?? '', /changes state/);
  assert.equal(contextualReasons(storage('localStorage.setItem(key, value); throw new Error(key);'))[0], undefined);
  assert.equal(contextualReasons(storage('localStorage.setItem(key, value); throw new Error(key);')).length, 1);
  assert.deepEqual(check('function save() { try { localStorage.setItem("a", "b"); } catch {} }'), []);
  assert.match(
    check('function save(localStorage: Store) { try { localStorage.setItem("a", "b"); } catch {} }')[0]
      .contextualReason ?? '',
    /browser global/,
  );

  const parsing = (body: string) => `function read(raw: string) { try { ${body} } catch {} done(); }`;
  assert.equal(typedCheck(parsing('return JSON.parse(raw);')).length, 0);
  assert.equal(typedCheck(parsing('return new Widget(JSON.parse(raw));')).length, 1);
  assert.equal(contextualReasons(parsing('return new Widget(JSON.parse(raw));'))[0], undefined);
  assert.equal(typedCheck(parsing('const data = JSON.parse(raw); return data;')).length, 0);
  // A same-named local in a nested function is not the parsed value, so the call is unrelated and plain.
  assert.equal(
    contextualReasons(parsing('const data = JSON.parse(raw); return [1].map((data) => save(data)).concat(data);'))[0],
    undefined,
  );
  assert.match(
    contextualReasons(parsing('const data = JSON.parse(raw); return save(data);'))[0] ?? '',
    /uses the parsed value/,
  );

  const flag = (nested: string) => `async function run(work: () => Promise<void>) {
    let success = false;
    try { await work(); success = true; } catch (err) { console.error(err); }
    ${nested}
  }`;
  assert.deepEqual(typedCheck(flag('record(success);')), []);
  assert.match(
    check(flag('record((() => { const success = 1; return success; })());'))[0]?.contextualReason ?? '',
    /different variable/,
  );
});
