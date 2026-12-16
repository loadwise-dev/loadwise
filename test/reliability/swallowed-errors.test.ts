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
