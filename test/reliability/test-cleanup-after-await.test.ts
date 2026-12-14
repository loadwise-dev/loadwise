import assert from 'node:assert/strict';
import path from 'node:path';
import test from 'node:test';
import { analyzeFile } from '../../lib/reliability/analyze.js';
import { withProgram } from '../performance/helpers.js';

const ruleId = 'test-cleanup-after-await';

function findings(source: string, file = 'test/suite.test.ts') {
  return withProgram('', { [file]: source }, (program, main) => {
    const sourcePath = path.join(path.dirname(main.fileName), file);
    const sourceFile = program
      .getSourceFiles?.()
      .find((candidate) => path.normalize(candidate.fileName) === sourcePath);
    assert.ok(sourceFile);
    return analyzeFile(program, sourceFile).filter((finding) => finding.ruleId === ruleId);
  });
}

const spawnImport = "import { spawn } from 'node:child_process';\n";

test('cleanup checks recognize unchanged CommonJS bindings outside child_process', () => {
  const source = [
    "var { test: run } = require('node:test');",
    "let http = require('node:http');",
    "var { watch } = require('node:fs');",
    "let { Worker: Runner } = require('node:worker_threads');",
    "run('server', async () => { const server = http.createServer().listen(0); await ready(); server.close(); });",
    "run('watcher', async () => { const watcher = watch('file'); await ready(); watcher.close(); });",
    "run('worker', async () => { const worker = new Runner('worker.js'); await ready(); worker.terminate(); });",
  ].join('\n');
  assert.deepEqual(
    findings(source).map(({ line }) => line),
    [5, 6, 7],
  );
  assert.deepEqual(findings(source + '\nrun = customRunner;'), []);
});

test('cleanup checks skip vendored, compiled and generated tests', () => {
  const source = "it('serves', async () => { const server = app.listen(0); await ready(); server.close(); });";
  assert.equal(findings(source).length, 1);
  assert.deepEqual(findings(source, 'vendored/suite.test.ts'), []);
  assert.deepEqual(findings(source, 'src/compiled/suite.test.ts'), []);
  assert.deepEqual(findings('// @generated\n' + source), []);
});

test('reports cleanup after a rejecting wait when the test call has timeout or options arguments', () => {
  const body = 'async () => { const server = http.createServer().listen(0); await ready(); server.close(); }';
  const tests = [
    ['@jest/globals', `test('serves', ${body}, 10_000)`],
    ['vitest', `test('serves', ${body}, 10_000)`],
    ['vitest', `test('serves', ${body}, {timeout: 10_000})`],
    ['vitest', `test('serves', {timeout: 10_000}, ${body})`],
    ['node:test', `test('serves', {timeout: 10_000}, ${body})`],
  ];
  for (const [runner, call] of tests) {
    const source = `import {test} from '${runner}';\nimport http from 'node:http';\n${call};`;
    const expectedColumn = call.indexOf('server.close()') + 1;
    assert.deepEqual(
      findings(source).map(({ ruleId, line, column }) => [ruleId, line, column]),
      [[ruleId, 3, expectedColumn]],
      source,
    );
    const safe = source.replace('await ready(); server.close();', 'try { await ready(); } finally { server.close(); }');
    assert.deepEqual(findings(safe), [], safe);
  }
  const unrelated = `import http from 'node:http'; declare function test(name: string, run: () => Promise<void>, timeout: number): void; test('serves', ${body}, 10_000);`;
  assert.deepEqual(findings(unrelated), []);
});

test('catch jumps that bypass cleanup leave a resource open', () => {
  const source = (jump: string) => `it('serves', async () => {
    outer: for (const item of items) {
      const server = app.listen(0);
      try { await ready(item); } catch { ${jump} }
      server.close();
    }
  });`;
  for (const jump of ['break;', 'continue;', 'if (skip) continue outer;']) {
    assert.equal(findings(source(jump)).length, 1, jump);
  }
  for (const local of ['while (retry) { break; }', 'switch (item) { default: break; }']) {
    assert.deepEqual(findings(source(local)), [], local);
  }
});

test('reports cleanup reached only after an await in the test', () => {
  const tests = [
    spawnImport +
      "test('x', async () => { const child = spawn('node'); await once(child.stdout, 'data'); child.kill(); });",
    "it('x', async () => { const server = app.listen(0); await fetch('/'); server.close(); });",
    "import http from 'node:http'; it('x', async () => { const server = http.createServer().listen(0); await fetch('/'); server.close(); });",
    "import { Worker as Runner } from 'node:worker_threads'; it('x', async () => { const worker = new Runner('worker.js'); await ready(); await worker.terminate(); });",
    "const { watch } = require('node:fs'); it('x', async () => { const watcher = watch('x'); await ready(); watcher.close(); });",
    "import chokidar from 'chokidar'; it('x', async () => { const watcher = chokidar.watch('x'); await ready(); await watcher.close(); });",
    "it('x', async () => { const timer = setInterval(() => {}, 10); await ready(); clearInterval(timer); });",
    spawnImport +
      "test('x', async (t) => { const child = spawn('node'); await ready(); t.after(() => child.kill()); });",
    spawnImport +
      "test('x', async ({ onTestFinished }) => { const child = spawn('node'); await ready(); onTestFinished(() => child.kill()); });",
    spawnImport +
      "test('x', async () => { const child = spawn('node'); const stop = () => child.kill(); await ready(); child.kill(); });",
    spawnImport +
      "test('x', async () => { const child = spawn('node'); await ready(); cleanups.push(() => child.kill()); child.kill(); });",
    spawnImport +
      "test('x', async () => { const child = spawn('node'); const guard = { stop() { child.kill(); } }; await ready(); child.kill(); });",
    spawnImport +
      "test('x', async () => { const child = spawn('node'); (() => child.kill()); await ready(); child.kill(); });",
    spawnImport +
      "test('x', async () => { const child = spawn('node'); try {} finally { await ready(); child.kill(); } });",
    spawnImport +
      "import { test as nodeTest } from 'node:test'; nodeTest['only']('x', async () => { const child = spawn('node'); await ready(); child.kill(); });",
  ];
  for (const source of tests)
    assert.deepEqual(
      findings(source).map((finding) => finding.ruleId),
      [ruleId],
      source,
    );
});

test('does not treat event, timer or suite-level registrations as teardown', () => {
  const registrations = [
    "child.on('error', () => child.kill());",
    "child.stdout.on('data', () => child.kill());",
    "child.once('exit', () => child.kill());",
    "process.addListener('SIGINT', () => child.kill());",
    "signal.addEventListener('abort', () => child.kill());",
    'setTimeout(() => child.kill(), 5000);',
    'setInterval(() => child.kill(), 5000);',
    'afterAll(() => child.kill());',
    "await new Promise((resolve) => { emitter.on('data', () => { child.kill(); resolve(); }); });",
  ];
  for (const registration of registrations) {
    const source =
      spawnImport +
      `test('x', async () => { const child = spawn('node'); ${registration} await ready(); child.kill(); });`;
    assert.equal(findings(source).length, 1, source);
  }
});

const inTest = (body: string) => `${spawnImport}test('x', async () => { const child = spawn('node'); ${body} });`;

test('leaves cleanup alone when the rejection is caught before it', () => {
  const bodies = [
    'try { await ready(); } catch {} child.kill();',
    'try { await ready(); } catch (error) { console.log(error); } child.kill();',
    'try { try { await ready(); } catch (error) { throw error; } } catch {} child.kill();',
    'await ready().catch(() => {}); child.kill();',
    'await ready().catch(ignore); child.kill();',
  ];
  for (const body of bodies) assert.deepEqual(findings(inTest(body)), [], body);
});

test('reports cleanup that a caught rejection can still skip', () => {
  const bodies = [
    'try { await ready(); child.kill(); } catch {}',
    'try { await ready(); } catch (error) { throw error; } child.kill();',
    'try { await ready(); } catch { return; } child.kill();',
    'try { await ready(); } catch {} await settle(); child.kill();',
    'await ready().catch((error) => { throw error; }); child.kill();',
  ];
  for (const body of bodies) assert.equal(findings(inTest(body)).length, 1, body);
});

const withAfterEach = (preamble: string, hook = 'afterEach') =>
  `${spawnImport}${preamble}
test('x', async () => { const child = spawn('node'); ${hook}(() => child.kill()); await ready(); child.kill(); });`;

test('reports an in-test afterEach from a runner that does not run it as teardown', () => {
  const sources = [
    withAfterEach("import test, { afterEach } from 'node:test';"),
    withAfterEach("import { afterEach, test } from '@jest/globals';"),
    withAfterEach("import { afterEach, test } from 'bun:test';"),
    withAfterEach("import test from 'node:test';", 'test.afterEach'),
    withAfterEach('jest.useFakeTimers();'),
    withAfterEach('jest.useFakeTimers();', 'test.afterEach'),
  ];
  for (const source of sources) assert.equal(findings(source).length, 1, source);
});

test('treats any other in-test afterEach as protection', () => {
  const sources = [
    withAfterEach(''),
    withAfterEach('', 'test.afterEach'),
    withAfterEach("import { afterEach } from 'mocha';"),
    withAfterEach('const jest = { run() {} }; jest.run();'),
  ];
  for (const source of sources) assert.deepEqual(findings(source), [], source);
});

test('treats a local afterEach registrar as protection in a file that uses jest', () => {
  const source = withAfterEach(
    'jest.useFakeTimers(); const hooks = { afterEach(fn) { stack.defer(fn); } };',
    'hooks.afterEach',
  );
  assert.deepEqual(findings(source), []);
});

test('does not treat a local object literal mock named app as a listener', () => {
  const source =
    "const app = { listen() { return { close() {} }; } }; it('x', async () => { const server = app.listen(); await ready(); server.close(); });";
  assert.deepEqual(findings(source), []);
});

test('leaves protected, escaped, synchronous and unrelated cleanup alone', () => {
  const tests = [
    "test('x', async (context) => { const child = spawn('node'); context.after(() => child.kill()); await once(child.stdout, 'data'); child.kill(); });",
    "test('x', async (context) => { const child = spawn('node'); context.onTestFinished(() => child.kill()); await ready(); child.kill(); });",
    "test('x', async ({ onTestFinished }) => { const child = spawn('node'); onTestFinished(() => child.kill()); await ready(); child.kill(); });",
    "test('x', async ({ onTestFinished: cleanUp }) => { const child = spawn('node'); cleanUp(() => child.kill()); await ready(); child.kill(); });",
    "import { onTestFinished } from 'vitest'; test('x', async () => { const child = spawn('node'); onTestFinished(() => child.kill()); await ready(); child.kill(); });",
    "test('x', async () => { const child = spawn('node'); try { await ready(); } finally { child.kill(); } });",
    "test('x', async () => { const child = spawn('node'); try { await ready(); } catch { child.kill(); throw new Error('failed'); } child.kill(); });",
    "test('x', async () => { const child = spawn('node'); await helper(child); child.kill(); });",
    "test('x', async () => { const child = spawn('node'); await ready(); child.kill(); return child; });",
    "test('x', async () => { const child = spawn('node'); function late() { return async () => { await ready(); }; } child.kill(); });",
    "test('x', async () => { const child = spawn('node'); await ready(); const cleanup = () => child.kill(); });",
    "test('x', async () => { await setup(); const child = spawn('node'); child.kill(); });",
    "test('x', async () => { const child = spawn('node'); await child.kill(); });",
    "test('x', async () => { const child = spawn('node'); child.kill(); await ready(); child.kill(); });",
    "let child; afterEach(() => child.kill()); test('x', async () => { child = spawn('node'); await ready(); });",
    "test('x', async () => { function spawn() { return { kill() {} }; } const child = spawn(); await ready(); child.kill(); });",
    "function helper() { return test; } helper()('x', async () => { const child = spawn('node'); await ready(); child.kill(); });",
    "test('x', async (t) => { const child = spawn('node'); using _guard = { [Symbol.dispose]() { child.kill(); } }; await ready(); child.kill(); });",
    "test('x', async (t) => { const child = spawn('node'); await using _guard = { [Symbol.asyncDispose]: async () => { child.kill(); } }; await ready(); child.kill(); });",
    "test('x', async (t) => { const child = spawn('node'); using stack = new DisposableStack(); stack.defer(() => child.kill()); await ready(); child.kill(); });",
    "test('x', async (t) => { const child = spawn('node'); t.teardown(() => child.kill()); await ready(); child.kill(); });",
    "test('x', async (t) => { const child = spawn('node'); registerCleanup(() => child.kill()); await ready(); child.kill(); });",
    "test('x', async (t) => { const child = spawn('node'); cleanups.push(() => child.kill()); await ready(); child.kill(); });",
    "test('x', async (t) => { const child = spawn('node'); register({ onClose: () => child.kill() }); await ready(); child.kill(); });",
    "test('x', async (t) => { const child = spawn('node'); t.after(() => new Promise((resolve) => { child.kill(); resolve(); })); await ready(); child.kill(); });",
    "test('x', async ({ onTestFailed }) => { const child = spawn('node'); onTestFailed(() => child.kill()); await ready(); child.kill(); });",
  ];
  for (const source of tests) assert.deepEqual(findings(spawnImport + source), [], source);
});

test('runs only in test files, test directories and end-to-end sources', () => {
  const source = spawnImport + "test('x', async () => { const child = spawn('node'); await ready(); child.kill(); });";
  for (const file of ['src/service.spec.ts', 'tests/service.ts', 'cypress/service.ts']) {
    assert.equal(findings(source, file).length, 1, file);
  }
  assert.deepEqual(findings(source, 'src/service.ts'), []);
  assert.deepEqual(findings(source, 'test/test-helpers.ts'), []);
  assert.deepEqual(findings(source, 'test/__fixtures__/suite.test.ts'), []);
});

test('skips Promise.allSettled on safe iterables and native two-arg then with literal handlers', () => {
  const safe = [
    "test('allSettled array', async () => { const child = spawn('node'); const p = ready(); await Promise.allSettled([p]); child.kill(); });",
    "test('allSettled typed array', async () => { const child = spawn('node'); const ps = [ready()]; await Promise.allSettled(ps); child.kill(); });",
    "test('two-arg then literal', async () => { const child = spawn('node'); await Promise.resolve().then(() => 1, () => 0); child.kill(); });",
    "test('two-arg then identifier params', async () => { const child = spawn('node'); await Promise.resolve(1).then(value => 1, reason => 0); child.kill(); });",
  ];
  for (const source of safe) assert.deepEqual(findings(spawnImport + source), [], source);

  const unsafe = [
    "test('allSettled call arg', async () => { const child = spawn('node'); await Promise.allSettled([ready()]); child.kill(); });",
    "test('shadowed Promise', async () => { const Promise = { allSettled: async (x: unknown[]) => x }; const child = spawn('node'); const p = ready(); await Promise.allSettled([p]); child.kill(); });",
    "test('custom thenable', async () => { const custom = { then(a: () => number, b: () => number) { return a() + b(); } }; const child = spawn('node'); await custom.then(() => 1, () => 0); child.kill(); });",
    "test('throwing then handler', async () => { const child = spawn('node'); await Promise.resolve().then(() => { throw new Error('boom'); }, () => 0); child.kill(); });",
    "test('throwing parameter initializer', async () => { const child = spawn('node'); await Promise.resolve().then((value = fail()) => 1, () => 0); child.kill(); });",
  ];
  for (const source of unsafe) {
    const full = spawnImport + source;
    assert.deepEqual(
      findings(full).map(({ line, column }) => [line, column]),
      [[2, full.split('\n')[1].lastIndexOf('child.kill()') + 1]],
      source,
    );
  }
});

test('computes Jest runner presence once per file while preserving runner, shadowed, and local registrar behavior', () => {
  const repeated = Array.from({ length: 200 }, (_, index) => [
    `test('case ${index}', async () => {`,
    `  const child${index} = spawn('node');`,
    `  afterEach(() => child${index}.kill());`,
    '  await ready();',
    `  child${index}.kill();`,
    '});',
  ])
    .map((lines) => lines.join('\n'))
    .join('\n');
  assert.deepEqual(findings(spawnImport + repeated), []);

  const buggyControl = [
    "test('buggy', async () => {",
    "  const buggyChild = spawn('node');",
    '  await ready();',
    '  buggyChild.kill();',
    '});',
  ].join('\n');
  assert.deepEqual(
    findings(spawnImport + repeated + '\n' + buggyControl).map(({ ruleId, line, column }) => [ruleId, line, column]),
    [[ruleId, 1 + 200 * 6 + 4, 3]],
  );

  const jestGlobal =
    spawnImport +
    "jest.useFakeTimers();\ntest('x', async () => { const child = spawn('node'); afterEach(() => child.kill()); await ready(); child.kill(); });";
  assert.equal(findings(jestGlobal).length, 1);

  const shadowedJest =
    spawnImport +
    "const jest = { useFakeTimers() {} };\ntest('x', async () => { const child = spawn('node'); afterEach(() => child.kill()); await ready(); child.kill(); });";
  assert.deepEqual(findings(shadowedJest), []);

  const localRegistrar =
    spawnImport +
    "const suite = { afterEach(fn: () => void) { return fn; } };\ntest('x', async () => { const child = spawn('node'); suite.afterEach(() => child.kill()); await ready(); child.kill(); });";
  assert.deepEqual(findings(localRegistrar), []);
});

test('scans a deeply chained file for Jest usage without overflowing the call stack', () => {
  const chain = Array.from({ length: 5000 }, () => '1').join(' + ');
  const source = `${withAfterEach('')}\nconst total = ${chain};`;
  assert.deepEqual(findings(source), []);
});
