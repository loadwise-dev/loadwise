import assert from 'node:assert/strict';
import test from 'node:test';
import type { Node } from 'typescript';
import { ts } from '../../lib/shared/analysis/compiler.js';
import { analyzeFile } from '../../lib/reliability/analyze.js';
import { checkPromiseUsage } from '../../lib/reliability/promise-usage.js';
import { withProgram } from '../performance/helpers.js';

const nativeFixture =
  process.env.PERF_CHECK_TEST_NATIVE === '1' ? await import('../performance/native-fixture.js') : undefined;

test('async executor rejection can escape through returned thenables, unsafe catches, and delay arguments', () => {
  const lines = [
    "import { setTimeout as delay } from 'node:timers/promises';",
    'declare function work(): Promise<void>;',
    'declare const raw: string;',
    'declare const Constructor: any;',
    'const overridden = [1];',
    'overridden[Symbol.iterator] = () => { throw new Error(); };',
    'new Promise<void>(async (resolve) => { await delay(100, work()); resolve(); });',
    'new Promise<void>(async (resolve) => { await delay(raw as unknown as number); resolve(); });',
    'new Promise<void>(async (resolve) => { await delay(100, 1); resolve(); });',
    'new Promise<void>(async (resolve) => work());',
    'new Promise<void>(async (resolve, reject) => { try { return work(); } catch (error) { reject(error); } resolve(); });',
    'new Promise<void>(async (resolve, reject) => { try { return await work(); } catch (error) { reject(error); } resolve(); });',
    'new Promise<void>(async (resolve, reject) => { try { await work(); } catch ({ message }) { reject(message); } resolve(); });',
    'new Promise<void>(async (resolve, reject) => { try { await work(); } catch (error) { reject(error); await work(); } resolve(); });',
    'new Promise<void>(async (resolve, reject, value = JSON.parse(raw)) => resolve(value));',
    'new Promise<void>(async (resolve, reject) => { try { await work(); } catch (error) { if (error instanceof Constructor) reject(error); else reject(error); } resolve(); });',
    'new Promise<void>(async (resolve, reject) => { for (const item of overridden) { try { await work(); } catch (error) { reject(error); } } resolve(); });',
    'new Promise<void>(async (resolve, reject) => { reject = () => {}; try { await work(); } catch (error) { reject(error); } resolve(); });',
    'new Promise<string>(async (resolve) => resolve(notInitialized));',
    'const notInitialized = "later";',
    'const message = { toString() { throw new Error("message"); } };',
    'new Promise<Error>(async (resolve) => resolve(new Error(message as unknown as string)));',
    'new Promise<void>(async (resolve) => { await delay(100, undefined, { ref: false }); resolve(); });',
    'function timeout(seconds: number) { return new Promise<void>(async (resolve) => { await delay(seconds * 1_000); resolve(); }); }',
    'new Promise<void>(async (resolve, reject) => { try { await work(); } catch (error) { await work(); reject(error); } resolve(); });',
    'new Promise<void>(async (resolve, reject) => { try { await work(); } catch (error) { if (raw) reject(error); } resolve(); });',
  ];
  const findings = scan(lines.join('\n')).filter(({ ruleId }) => ruleId === 'async-promise-executor');
  assert.deepEqual(
    findings.map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
    [
      [7, false],
      [8, false],
      [9, true],
      [10, false],
      [11, false],
      [13, false],
      [14, true],
      [15, true],
      [16, true],
      [17, true],
      [18, false],
      [19, true],
      [22, true],
      [23, true],
      [24, true],
      [25, false],
      [26, false],
    ],
  );
  assert.match(findings.find(({ line }) => line === 14)?.contextualReason ?? '', /after.*settled/);
});

test('async executor failure scanning is stack-safe on long operator chains', () => {
  const operators = Array.from({ length: 6_000 }, () => 'value').join(' + ');
  const source = `declare const value: number; new Promise<number>(async (resolve) => resolve(${operators}));`;
  const findings = scan(source, (program, file) => checkPromiseUsage(file, 'main.ts', program.getTypeChecker(), true));
  assert.equal(findings.filter(({ ruleId }) => ruleId === 'async-promise-executor').length, 1);
});

function scan(source: string, analyze = analyzeFile) {
  if (nativeFixture) return nativeFixture.withNativeFixture('main.ts', { 'main.ts': source }, analyze);
  return withProgram(source, {}, analyze);
}

test('native array predicates report definite asynchronous return types', () => {
  const findings = scan(`
    const rows: readonly number[] = [1, 2];
    const visible = async (_row: number) => false;
    rows.filter(visible);
    rows.some(async (row) => row > 0);
    rows.every(visible);
    rows.find(visible);
    rows.findIndex(visible);
    rows.filter((row) => row > 0);
    rows.some((row) => row > 0 ? Promise.resolve(true) : false);
    await Promise.all(rows.map(visible));
    const custom = { async filter(callback: (item: number) => Promise<boolean>) { return callback(1); } };
    await custom.filter(visible);
    const customSome: { some: number[]['some'] } = { some: () => false };
    customSome.some(async () => true);
  `).filter(({ ruleId }) => ruleId === 'async-array-predicate');

  assert.deepEqual(
    findings.map(({ line }) => line),
    [4, 5, 6, 7, 8],
  );
  assert.ok(findings.every(({ message, fix }) => /truthy/.test(message) && !fix));
});

test('ES2023 array predicates also require synchronous results', () => {
  const findings = scan(`/// <reference lib="es2023.array" />
    const rows: readonly number[] = [1, 2];
    rows.findLast(async (row) => row > 0);
    rows.findLastIndex(async (row) => row > 0);
    rows.findLastIndex((row) => row > 0);
  `).filter(({ ruleId }) => ruleId === 'async-array-predicate');
  assert.deepEqual(
    findings.map(({ line }) => line),
    [3, 4],
  );
});

test('without strictNullChecks only async functions prove a promise predicate', () => {
  const source = `
    interface Task { pending?: Promise<void>; inflight?: Promise<boolean> }
    const tasks: Task[] = [];
    tasks.filter((task) => task.pending);
    tasks.some((task) => task.inflight);
    const visible = async (_task: Task) => false;
    async function ready(_task: Task) { return true; }
    tasks.filter(visible);
    tasks.every(ready);
    tasks.some(async (task) => task.inflight !== undefined);
  `;
  const lines = (strict: boolean) =>
    withProgram(source, {}, analyzeFile, { strict })
      .filter(({ ruleId }) => ruleId === 'async-array-predicate')
      .map(({ line }) => line);
  assert.deepEqual(lines(false), [8, 9, 10]);
  assert.deepEqual(lines(true), [8, 9, 10]);
});

test('native array predicates ignore replaced methods by receiver and member identity', () => {
  const findings = scan(
    [
      'const rows: number[] = [1];',
      'rows.some = () => false;',
      'rows.some(async () => true);',
      'rows.every(async () => true);',
      'const other: number[] = [2];',
      'const alias = other;',
      'alias["some"] = () => false;',
      'other.some(async () => true);',
      'const untouched: number[] = [3];',
      'untouched.some(async () => true);',
      'function unrelated(rows: number[]) { rows.every = () => false; }',
      'const holder = { rows: [4], other: [5] };',
      'const nested = holder.rows;',
      'nested.some = () => false;',
      'holder["rows"].some(async () => true);',
      'holder.other.some(async () => true);',
    ].join('\n'),
  ).filter(({ ruleId }) => ruleId === 'async-array-predicate');
  assert.deepEqual(
    findings.map(({ line }) => line),
    [4, 10, 16],
  );
});

test('array predicates reuse a long const alias chain when array members have writes', (context) => {
  const aliasCount = 32;
  const predicateCount = 12;
  const tail = `receiver${aliasCount - 1}`;
  const prefix = [
    'const rows: number[] = [1];',
    ...Array.from(
      { length: aliasCount },
      (_, index) => `const receiver${index} = ${index ? `receiver${index - 1}` : 'rows'};`,
    ),
    'rows.some = () => false;',
  ];
  const source = [
    ...prefix,
    ...Array.from({ length: predicateCount }, () => `${tail}.some(async () => true); ${tail}.every(async () => true);`),
  ].join('\n');
  let aliasLookups = 0;
  const findings = scan(source, (program, sourceFile) => {
    const checker = program.getTypeChecker();
    const getSymbolAtLocation = checker.getSymbolAtLocation.bind(checker);
    context.mock.method(checker, 'getSymbolAtLocation', (node: Node) => {
      if (ts.isIdentifier(node) && /^receiver[0-9]+$/.test(node.text)) aliasLookups++;
      return getSymbolAtLocation(node);
    });
    return checkPromiseUsage(sourceFile, 'main.ts', checker, true);
  });
  assert.deepEqual(
    findings.map(({ ruleId, line }) => [ruleId, line]),
    Array.from({ length: predicateCount }, (_, index) => ['async-array-predicate', prefix.length + index + 1]),
  );
  assert.ok(aliasLookups <= aliasCount + 2 * predicateCount, `unexpected alias lookups: ${aliasLookups}`);
});

test('array predicate writes follow this across methods and keep receiver scopes distinct', () => {
  const findings = scan(
    [
      'class Rows {',
      '  rows: number[] = [1];',
      '  static rows: number[] = [2];',
      '  replace() { this.rows.some = () => false; }',
      '  check() { this["rows"].some(async () => true); }',
      '  static check() { this.rows.some(async () => true); }',
      '  others() { this.rows.every(async () => true); }',
      '  nested() { function unrelated(this: { rows: number[] }) { this.rows.some(async () => true); } }',
      '}',
      'class Other { rows: number[] = []; check() { this.rows.some(async () => true); } }',
      'function local(this: { rows: number[] }) { this.rows.some = () => false; this.rows.some(async () => true); }',
    ].join('\n'),
  ).filter(({ ruleId }) => ruleId === 'async-array-predicate');
  assert.deepEqual(
    findings.map(({ line }) => line),
    [6, 7, 8, 10],
  );
});

test('built-in Promise constructors report inline and resolved async executors', () => {
  const findings = scan(`
    const lookup = () => Promise.reject(new Error('lookup failed'));
    export function inline() { return new Promise<string>(async (resolve) => resolve(await lookup())); }
    async function execute(resolve: (value: string) => void) { resolve(await lookup()); }
    export function named() { return new Promise<string>(execute); }
    const alias = async (resolve: (value: string) => void) => resolve(await lookup());
    export function constant() { return new Promise<string>(alias); }
    export function forwarded() { return new Promise<string>((resolve, reject) => lookup().then(resolve, reject)); }
    export async function ordinary() { return await lookup(); }
    export function custom(Promise: new (callback: () => Promise<void>) => unknown) { return new Promise(async () => { await null; }); }
    export function shadowed(Promise: PromiseConstructor) { return new Promise(async () => { await null; }); }
    async function reassigned() {}
    reassigned = () => Promise.resolve();
    new Promise(reassigned);
    async function reassignedByPattern() {}
    ({ reassignedByPattern } = { reassignedByPattern() { return Promise.resolve(); } });
    new Promise(reassignedByPattern);
    function syncExecutor() {}
    new Promise(syncExecutor);
    async function* generator() {}
    new Promise(generator);
    new Promise(async function* () {});
  `).filter(({ ruleId }) => ruleId === 'async-promise-executor');

  assert.deepEqual(
    findings.map(({ line }) => line),
    [3, 5, 7],
  );
  assert.ok(findings.every(({ message, fix }) => /pending/.test(message) && !fix));
});

test('async executors whose whole body forwards failures from a try to reject are not reported', () => {
  const findings = scan(`
    declare function lookup(): Promise<string>;
    declare function cleanup(): void;
    new Promise<string>(async (resolve, reject) => {
      try { resolve(await lookup()); } catch (error) { reject(error); }
    });
    new Promise<string>(async (done, fail) => {
      try { done(await lookup()); } catch { fail(new Error('lookup failed')); } finally { cleanup(); }
    });
    async function execute(resolve: (value: string) => void, reject: (reason: unknown) => void) {
      try { resolve(await lookup()); } catch (error) { reject(error); }
    }
    new Promise<string>(execute);
    new Promise<string>(async (resolve, reject) => {
      const value = await lookup();
      try { resolve(value); } catch (error) { reject(error); }
    });
    new Promise<string>(async (resolve, reject) => {
      try { resolve(await lookup()); } catch (error) { console.log(error); }
    });
    new Promise<string>(async (resolve, reject) => {
      try { resolve(await lookup()); } catch (error) { await lookup(); reject(error); }
    });
    new Promise<string>(async (resolve, reject) => {
      try { resolve(await lookup()); } catch (error) { reject(error); } finally { await lookup(); }
    });
    new Promise<string>(async (resolve, reject) => {
      try { resolve(await lookup()); } catch (error) { const reject = cleanup; reject(); }
    });
    new Promise<string>(async (resolve, reject) => {
      try { resolve(await lookup()); } catch (error) {
        if (error instanceof TypeError) { return reject(new Error(error.message)); }
        reject(error);
      }
    });
    new Promise<string>(async (resolve, reject) => {
      try { resolve(await lookup()); } catch (error) { if (error instanceof TypeError) reject(error); }
    });
  `).filter(({ ruleId }) => ruleId === 'async-promise-executor');

  assert.deepEqual(
    findings.map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
    [
      [7, true],
      [14, false],
      [18, false],
      [21, false],
      [24, false],
      [27, false],
      [30, true],
      [36, false],
    ],
  );
});

test('named Promise executors look up each write once and distinguish shadowed bindings', (context) => {
  const source = [
    'async function safe() { await null; }',
    'function shadow() { async function safe() {} safe = () => Promise.resolve(); }',
    'async function changed() {}',
    'changed = () => Promise.resolve();',
    ...Array.from({ length: 8 }, () => 'new Promise(safe); new Promise(changed);'),
  ].join('\n');
  let lookedUpWrites = 0;
  const findings = scan(source, (program, sourceFile) => {
    const checker = program.getTypeChecker();
    const getSymbolAtLocation = checker.getSymbolAtLocation.bind(checker);
    context.mock.method(checker, 'getSymbolAtLocation', (node: Node) => {
      if (ts.isIdentifier(node) && ts.isAssignmentTarget(node)) lookedUpWrites++;
      return getSymbolAtLocation(node);
    });
    return checkPromiseUsage(sourceFile, 'main.ts', checker, true);
  });
  assert.deepEqual(
    findings.map(({ line }) => line),
    [5, 6, 7, 8, 9, 10, 11, 12],
  );
  assert.equal(lookedUpWrites, 2);
});

test('named Promise executors share the declaration write index across referring files', (context) => {
  const calls = 'new Promise(unchanged); new Promise(changed);';
  withProgram(
    calls,
    {
      'other.ts': calls,
      'declarations.ts':
        'async function unchanged() { await null; } async function changed() {} changed = () => Promise.resolve();',
    },
    (program, main) => {
      const other = program.getSourceFiles?.().find((file) => file.fileName.endsWith('other.ts'));
      assert.ok(other);
      const checker = program.getTypeChecker();
      const getSymbolAtLocation = checker.getSymbolAtLocation.bind(checker);
      let lookedUpWrites = 0;
      context.mock.method(checker, 'getSymbolAtLocation', (node: Node) => {
        if (ts.isIdentifier(node) && node.text === 'changed' && ts.isAssignmentTarget(node)) lookedUpWrites++;
        return getSymbolAtLocation(node);
      });
      for (const file of [main, other]) {
        const findings = checkPromiseUsage(file, file.fileName, checker, true);
        assert.deepEqual(
          findings.map(({ column }) => column),
          [13],
        );
      }
      assert.equal(lookedUpWrites, 1);
    },
    { moduleDetection: ts.ModuleDetectionKind.Legacy },
  );
});

test('replacing the global Promise does not prove built-in executor semantics', () => {
  for (const target of ['Promise', 'globalThis.Promise', 'globalThis["Promise"]']) {
    const source = [
      'declare const replacement: PromiseConstructor;',
      target + ' = replacement;',
      'new Promise(async () => { await null; });',
    ].join('\n');
    assert.deepEqual(
      scan(source).filter(({ ruleId }) => ruleId === 'async-promise-executor'),
      [],
      target,
    );
  }

  const findings = scan(`
    function customize(Promise: PromiseConstructor, replacement: PromiseConstructor) {
      Promise = replacement;
    }
    new Promise(async () => { await null; });
  `).filter(({ ruleId }) => ruleId === 'async-promise-executor');
  assert.deepEqual(
    findings.map(({ line }) => line),
    [5],
  );
});

test('const aliases prove a global Promise write without confusing unrelated objects', () => {
  const lines = [
    'declare const replacement: PromiseConstructor;',
    'const host = globalThis;',
    'const alias = host;',
    'alias["Promise"] = replacement;',
    'new Promise(async () => { await null; });',
  ];
  assert.deepEqual(
    scan(lines.join('\n')).filter(({ ruleId }) => ruleId === 'async-promise-executor'),
    [],
  );

  lines[1] = 'const host = { Promise };';
  const findings = scan(lines.join('\n')).filter(({ ruleId }) => ruleId === 'async-promise-executor');
  assert.deepEqual(
    findings.map(({ line }) => line),
    [5],
  );
});

test('cleanup rejection escapes an async executor even if a separate callback settles the caller', () => {
  const source = `
    declare function start(callback: () => void): Promise<void>;
    declare function cleanup(): Promise<void>;
    new Promise<void>(async (resolve, reject) => {
      try { await start(() => resolve()); } catch (error) { reject(error); }
      finally { await cleanup(); }
    });
  `;
  const findings = (body: string) => scan(body).filter(({ ruleId }) => ruleId === 'async-promise-executor');
  const [cleanup] = findings(source);
  assert.equal(cleanup.contextualReason, undefined);
  assert.match(cleanup.message, /finally.*unhandled.*settle/i);
  const [outside] = findings(source.replace('finally { await cleanup(); }', 'await cleanup();'));
  assert.doesNotMatch(outside.message, /finally/);
  assert.deepEqual(findings(source.replace('finally { await cleanup(); }', '')), []);
});

test('async executors keep reporting awaited work that can leave callers pending', () => {
  const findings = scan(`
    declare function subscribe(): Promise<void>;
    declare function request(): Promise<{ on(event: string, listener: () => void): void }>;
    declare function next(): string | undefined;
    declare const emitter: { once(event: string, listener: () => void): void };
    new Promise<void>(async (resolve) => {
      emitter.once('message', () => resolve());
      await subscribe();
    });
    new Promise<void>(async (resolve) => {
      const stream = await request();
      stream.on('data', () => resolve());
    });
    new Promise<boolean>(async (resolve) => {
      while (next()) {
        await subscribe().then(() => { throw new Error('Wrong status'); });
      }
      resolve(true);
    });
    new Promise<void>(async (resolve) => {
      resolve();
      throw new Error('sync failure');
    });
    new Promise<void>(async (resolve, reject) => {
      try { await subscribe(); } catch (error) { reject(error); }
      await subscribe();
      resolve();
    });
    new Promise<void>(async (resolve, reject) => {
      try { await subscribe(); } catch (error) { reject(error); } finally { await subscribe(); }
      resolve();
    });
  `).filter(({ ruleId }) => ruleId === 'async-promise-executor');

  assert.deepEqual(
    findings.map(({ line, contextualReason }) => [line, contextualReason]),
    [6, 10, 14, 20, 24, 29].map((line) => [line, undefined]),
  );
});

test('async executors that forward every failure are quiet and only lose unexpected sync errors as contextual', () => {
  const findings = scan(`
    import { setTimeout as delay } from 'node:timers/promises';
    declare function cleanUp(): Promise<void>;
    declare function update(item: number): Promise<void>;
    declare const client: { on(event: string, listener: () => void): void };
    declare const items: number[];
    declare const raw: string;
    new Promise((resolve, reject) => {});
    new Promise(async () => {});
    new Promise<string>(async (resolve) => resolve('done'));
    new Promise<void>(async (resolve, reject) => { if (true) { resolve(); } else { reject(new Error('empty')); } });
    new Promise(async (resolve) => { resolve(JSON.parse(raw)); });
    new Promise(async (resolve, reject) => {
      const timer = setTimeout(async () => reject(new Error(await cleanUp().then(() => 'timed out'))), 60000);
      client.on('notification', async () => { clearTimeout(timer); resolve(true); });
    });
    new Promise<void>(async (ok, fail) => {
      for (const item of items) {
        try { await update(item); } catch (error) { fail(error); }
      }
      ok();
    });
    new Promise<void>(async (ok, fail) => {
      try { await update(1); ok(); } catch (error) { fail(error); } finally { await cleanUp(); }
    });
    new Promise<void>(async (ok, fail) => {
      try { await update(1); } catch (error) { fail(error); }
      client.on('done', () => ok());
    });
    new Promise<void>(async (_, reject) => {
      await delay(1000);
      reject(new Error('Timed out'));
    });
    new Promise<void>(async (_, reject) => {
      await delay(1000, undefined, { signal: AbortSignal.timeout(10) });
      reject(new Error('Timed out'));
    });
  `).filter(({ ruleId }) => ruleId === 'async-promise-executor');

  assert.deepEqual(
    findings.map(({ line, contextualReason }) => [line, /unexpected synchronous error/.test(contextualReason ?? '')]),
    [
      [12, true],
      [13, true],
      [17, true],
      [23, false],
      [26, true],
      [30, true],
      [34, false],
    ],
  );
  assert.equal(findings[3].contextualReason, undefined);
  assert.equal(findings[6].contextualReason, undefined);
});

test('async executors that arm a settling timer first are contextual', () => {
  const findings = scan(`
    declare function isEmpty(): Promise<boolean>;
    declare const condition: boolean;
    const waitForQueue = (ms = 15000) => new Promise<void>(async (resolve, reject) => {
      const timeout = setTimeout(() => reject(new Error('Timed out')), ms);
      while (!(await isEmpty())) {}
      clearTimeout(timeout);
      resolve();
    });
    new Promise<void>(async (resolve) => {
      setTimeout(() => { resolve(); }, 1500);
      await isEmpty();
      resolve();
    });
    new Promise<void>(async (resolve) => {
      if (condition) setTimeout(() => resolve(), 1500);
      await isEmpty();
      resolve();
    });
    new Promise<void>(async (resolve) => {
      await isEmpty();
      setTimeout(() => resolve(), 1500);
    });
    new Promise<void>(async (resolve) => {
      setTimeout(() => console.log('late'), 1500);
      await isEmpty();
      resolve();
    });
  `).filter(({ ruleId }) => ruleId === 'async-promise-executor');

  assert.deepEqual(
    findings.map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
    [
      [4, true],
      [10, true],
      [15, false],
      [20, false],
      [24, false],
    ],
  );
});

test('a separate timeout narrows the warning only for a promise consumed by that race alone', () => {
  const source = `declare function run(): Promise<void>;
    async function fetchData(payload: { value: string }) {
      const fallback = new Promise(resolve => { setTimeout(() => resolve(payload), 500); });
      const target = new Promise(async resolve => { await run(); resolve(payload); });
      return await Promise.race([target, fallback]);
    }`;
  const failures = (text: string) => scan(text).filter(({ ruleId }) => ruleId === 'async-promise-executor');
  for (const safe of [
    source,
    source.replace('const fallback', 'const options = { race: false }; options.race = true; const fallback'),
    source.replace(
      'const fallback',
      'Object.assign({}, { race: false, then: null, setTimeout: null }); const fallback',
    ),
    source.replace(
      'const fallback',
      'const options = { race: false }; const alias = options; alias["race"] = true; const fallback',
    ),
    source.replace('resolve(payload)', 'resolve(false)').replace('[target, fallback]', '[fallback, target]'),
    source.replace(
      'resolve => { setTimeout(() => resolve(payload), 500); }',
      '(_, fail) => setTimeout(() => fail(), 5)',
    ),
  ]) {
    const found = failures(safe);
    assert.equal(found.length, 1);
    assert.match(found[0].contextualReason ?? '', /Promise\.race.*unhandled/);
  }
  for (const unsafe of [
    source.replace('Promise.race', 'Promise.all'),
    source.replace('resolve =>', '(...resolve) =>'),
    source.replace('resolve =>', '(_, ...resolve) =>'),
    source.replace('const target', 'let target'),
    source.replace('const fallback', 'let fallback'),
    source.replace('setTimeout(()', 'if (payload) setTimeout(()'),
    source.replace('() => resolve(payload)', 'function* () { resolve(payload); }'),
    source.replace('resolve(payload)', 'resolve(run())'),
    source.replace('{ value: string }', 'Promise<string>'),
    source.replace('{ value: string }', 'unknown'),
    source.replace('{ value: string }', 'any'),
    source.replace('{ value: string }', '{ then?: Function }'),
    source.replace('500', 'Number(payload.value)'),
    source.replace('return await', 'await target; return await'),
    source.replace('const fallback', 'const leaked = () => ({ target }); const fallback'),
    source.replace('const fallback', 'setTimeout(() => console.log(target), 10); const fallback'),
    source.replace('const fallback', 'setTimeout = () => 0; const fallback'),
    source.replace('const fallback', 'globalThis.setTimeout = () => 0; const fallback'),
    source.replace('const fallback', 'Object.assign(payload, { then() {} }); const fallback'),
    source.replace('const fallback', '(payload as any).then = () => {}; const fallback'),
    source.replace('const fallback', 'Object.defineProperty(Promise, "race", { value: () => null }); const fallback'),
    source.replace('const fallback', 'Reflect.set(Promise, "race", () => null); const fallback'),
    source.replace('const fallback', 'Object.assign(Promise, { race: () => null }); const fallback'),
    source.replace('const fallback', 'const setTimeout = (...args: unknown[]) => 0; const fallback'),
    source.replace('const fallback', 'Promise.race = () => new Promise(() => {}); const fallback'),
    source.replace('const fallback', 'let alias = Promise; alias.race = () => new Promise(() => {}); const fallback'),
    source.replace(
      'const fallback',
      'const alias = Promise; alias["race"] = () => new Promise(() => {}); const fallback',
    ),
    source.replace(
      'const fallback',
      'const alias = globalThis.Promise; alias.race = () => new Promise(() => {}); const fallback',
    ),
  ]) {
    const found = failures(unsafe);
    assert.equal(found.length, 1, unsafe);
    assert.equal(found[0].contextualReason, undefined, unsafe);
  }
});

test('a forward reference can throw before an async executor arms its timer', () => {
  const findings = scan(`
    declare function work(): Promise<void>;
    new Promise<void>(async resolve => {
      const preparation = later;
      const later = 1;
      setTimeout(() => resolve(), 100);
      await work();
    });
  `).filter(({ ruleId }) => ruleId === 'async-promise-executor');
  assert.equal(findings.length, 1);
  assert.equal(findings[0].contextualReason, undefined);
});

test('a fallback timer must register, settle, and survive failure before it makes a warning contextual', () => {
  const findings = scan(`
    declare function work(): Promise<void>;
    declare function getDelay(): number;
    declare const raw: string;
    new Promise<void>(async (resolve) => {
      setTimeout(() => resolve(), getDelay());
      await work();
    });
    new Promise<unknown>(async (resolve) => {
      setTimeout(() => resolve(JSON.parse(raw)), 100);
      await work();
    });
    new Promise<void>(async (resolve) => {
      setTimeout(() => { if (raw) return; resolve(); }, 100);
      await work();
    });
    new Promise<void>(async (resolve) => {
      const preparation = JSON.parse(raw);
      setTimeout(() => resolve(), 100);
      await work();
    });
    new Promise<void>(async (resolve) => {
      const timer = setTimeout(() => resolve(), 100);
      try { await work(); } finally { clearTimeout(timer); }
      resolve();
    });
    new Promise<void>(async (resolve) => {
      const timer = setTimeout(() => resolve(), 100);
      clearTimeout(timer);
      await work();
      resolve();
    });
    new Promise<void>(async (resolve) => {
      const timer = setTimeout(() => resolve(), 100);
      await work();
      clearTimeout(timer);
      resolve();
    });
    new Promise<void>(async (resolve, reject, input = JSON.parse(raw)) => {
      setTimeout(() => resolve(), 100);
      await work();
    });
  `).filter(({ ruleId }) => ruleId === 'async-promise-executor');

  assert.deepEqual(
    findings.map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
    [
      [5, false],
      [9, false],
      [13, false],
      [17, false],
      [22, false],
      [27, false],
      [33, true],
      [39, false],
    ],
  );
});

test('async executors only forward failures through a finally and reject call that cannot fail first', () => {
  const findings = scan(`
    declare function work(): Promise<void>;
    declare function cleanup(): Promise<void>;
    declare function release(): void;
    declare function describe(error: unknown): Promise<Error>;
    declare const iterable: Iterable<number>;
    declare const list: readonly number[];
    new Promise<void>(async (resolve, reject) => {
      try { await work(); } catch (error) { reject(error); } finally { await cleanup(); resolve(); }
    });
    new Promise<void>(async (resolve, reject) => {
      try { await work(); resolve(); } catch (error) { reject(error); } finally { release(); }
    });
    new Promise<void>(async (resolve, reject) => {
      try { await work(); } catch (error) { reject(error); } finally { resolve(); }
    });
    new Promise<void>(async (resolve, reject) => {
      try { await work(); resolve(); } catch (error) { reject(await describe(error)); }
    });
    new Promise<void>(async (resolve, reject) => {
      try { await work(); resolve(); } catch (error) { reject((error as { response: { data: unknown } }).response.data); }
    });
    new Promise<void>(async (resolve, reject) => {
      for (const item of iterable) { try { await work(); } catch (error) { reject(error); } }
      resolve();
    });
    new Promise<void>(async (resolve, reject) => {
      for (const item of list) { try { await work(); } catch (error) { reject(error); } }
      resolve();
    });
  `).filter(({ ruleId }) => ruleId === 'async-promise-executor');

  assert.deepEqual(
    findings.map(({ line, contextualReason }) => [line, Boolean(contextualReason)]),
    [
      [8, false],
      [11, true],
      [17, false],
      [20, true],
      [23, true],
      [27, true],
    ],
  );
});

test('async-array-predicate skips vendored and generated sources', () => {
  const source = 'export function visible(rows: number[]) { return rows.filter(async (row) => row > 0); }';
  const ruleIdsIn = (file: string) =>
    withProgram(source, {}, (program, sourceFile) =>
      checkPromiseUsage(sourceFile, file, program.getTypeChecker(), true).map(({ ruleId }) => ruleId),
    );
  assert.deepEqual(ruleIdsIn('vendor/rows.ts'), []);
  assert.deepEqual(ruleIdsIn('src/rows.ts'), ['async-array-predicate']);
});
