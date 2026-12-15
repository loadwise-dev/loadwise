import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { test, type TestContext } from 'node:test';
import { lint } from '../helpers.js';
import type { Finding } from '../../../lib/shared/types.js';
import type { FileMap } from '../../types/project-files.js';
import { reasonOf } from '../../types/finding-reason.js';
// Loaded on use: these helpers load the bundled compiler, which the native engine run must not.
const loadedFixHelpers =
  process.env.PERF_CHECK_TEST_NATIVE === '1' ? undefined : await import('../site-fix-helpers.js');
const fixHelpers = () => {
  assert.ok(loadedFixHelpers, 'site-fix-helpers requires the bundled compiler');
  return loadedFixHelpers;
};

const ROUTE_RULE = 'async-route-unhandled-rejection';
const CALLBACK_RULE = 'async-callback-unhandled-rejection';
// Fix and package.json tests scan real files on the bundled compiler, which cannot share a process
// with the native one.
const onBundledEngine = { skip: process.env.PERF_CHECK_TEST_NATIVE === '1' };
const header = 'declare const app: any;\ndeclare function load(): Promise<string>;\n';

function manifest(expressRange: string) {
  return JSON.stringify({ name: 'fixture', dependencies: { express: expressRange } });
}

interface ScanOptions {
  express?: string;
  extra?: FileMap;
}

function scan(context: TestContext, source: string, { express = '^4.18.2', extra = {} }: ScanOptions = {}) {
  const files: FileMap = { 'app.ts': header + source, ...extra };
  if (express) files['package.json'] = manifest(express);
  return fixHelpers().scanWithFixes(context, files).findings;
}

function routeFindings(context: TestContext, source: string, options?: ScanOptions) {
  return scan(context, source, options).filter((finding) => finding.ruleId === ROUTE_RULE);
}

// Virtual files have no package.json, so the Express version is unknown and route findings are
// contextual.
function lintedRouteFindings(source: string) {
  return lint(header + source).filter((finding: Finding) => finding.ruleId === ROUTE_RULE);
}

function callbackFindings(source: string) {
  return lint(header + source).filter((finding: Finding) => finding.ruleId === CALLBACK_RULE);
}

test('empty, nullish and non-callable catch arguments leave awaited rejections unhandled', () => {
  const source = `
    setTimeout(async () => { await load().catch(); }, 0);
    setTimeout(async () => { await load().catch(undefined); }, 0);
    setTimeout(async () => { await load().catch(null); }, 0);
    setTimeout(async () => { await load().catch(42); }, 0);
    setTimeout(async () => { await load().catch(() => undefined); }, 0);
    setTimeout(async () => { try { await load().catch(); } catch {} }, 0);`;
  assert.deepEqual(
    callbackFindings(source).map(({ line }) => line),
    [4, 5, 6, 7],
  );
});

test('awaited catch handlers that propagate failures leave the callback or route exposed', () => {
  const source = `
    const fail = (error: unknown) => Promise.reject(error);
    function rethrow(error: unknown) { throw error; }
    setTimeout(async () => { await load().catch(error => { throw error; }); }, 0);
    setTimeout(async () => { await load().catch(error => Promise.reject(error)); }, 0);
    setTimeout(async () => { await load().catch(async error => { await load(); }); }, 0);
    setTimeout(async () => { await load().catch(fail); }, 0);
    setTimeout(async () => { await load().catch(rethrow); }, 0);
    setTimeout(async () => { try { await load().catch(fail); } catch {} }, 0);
    setTimeout(async () => { await load().catch(() => { try { throw 1; } catch { return []; } }); }, 0);
    setTimeout(async () => { await load().catch(() => { const later = () => { throw 1; }; }); }, 0);
    setTimeout(async () => { await load().catch(() => Promise.resolve('fallback')); }, 0);
    setTimeout(async () => { await load().catch(async () => 'fallback'); }, 0);
    setTimeout(async () => { await load().catch(() => load().catch(() => 'fallback')); }, 0);
    setTimeout(async () => { await load().catch(async () => { try { return await load(); } catch {} }); }, 0);`;
  assert.deepEqual(
    callbackFindings(source).map(({ line }) => line),
    [6, 7, 8, 9, 10],
  );
  assert.equal(
    lintedRouteFindings(
      "import 'express';\napp.get('/', async (req, res) => { await load().catch(error => { return Promise.reject(error); }); });",
    ).length,
    1,
  );
});

test('async callbacks distinguish a local helper fallback from reachable rejection paths', () => {
  const source = (helper: string, actual = '') =>
    helper + '\nsetTimeout(async () => { await recover(' + actual + '); }, 0);';
  assert.deepEqual(
    callbackFindings(source('async function recover() { try { return await load(); } catch { return undefined; } }')),
    [],
  );
  for (const escaping of [
    source('async function recover() { try { return load(); } catch { return undefined; } }'),
    source('async function recover() { try { return await load(); } catch { return load(); } }'),
    source('async function recover() { try { return await load(); } catch (err) { throw err; } }'),
    source(
      'async function recover() { try { return await load(); } catch { return undefined; } finally { await load(); } }',
    ),
    source('async function recover(value: string) { try { await load(); } catch { return undefined; } }', 'getValue()'),
    source(
      'declare const fallback: string; async function recover() { try { return await load(); } catch { return fallback; } }',
    ),
    source('async function recover() { try { return await load(); } catch { return undefined; } } recover = load;'),
    source(
      'async function recover() { try { return await load(); } catch { return undefined; } } ({ recover } = { recover: load });',
    ),
  ]) {
    assert.deepEqual(
      callbackFindings(escaping).map(({ line, column }) => [line, column]),
      [[4, 12]],
      escaping,
    );
  }
  const uninitialized = `async function recover(value: string) { try { await load(); } catch { return undefined; } }
      function schedule() {
        setTimeout(async () => { await recover(later); }, 0);
        return;
        const later = "uninitialized";
      }
      schedule();`;
  assert.deepEqual(
    callbackFindings(uninitialized).map(({ line, column }) => [line, column]),
    [[5, 20]],
  );
});

test('a guarded read can still reject when its nullable result is dereferenced after the catch', () => {
  const check = (message: string) =>
    callbackFindings(`
    type Detail = { value: string };
    type State = { detail: Detail; maybe?: Detail; nullable: Detail | null } | null | undefined;
    declare function read(): Promise<State>;
    async function check() {
      let state: State;
      try { state = await read(); }
      catch (error) { return { message: 'unavailable', error }; }
      return { message: ${message} };
    }
    setInterval(async () => { await check(); }, 1000);
  `);
  for (const message of ['state.detail.value', 'state!.detail.value', 'state?.maybe.value', 'state?.nullable.value']) {
    const findings = check(message);
    assert.equal(findings.length, 1);
    assert.equal(findings[0].contextualReason, undefined, message);
  }
  for (const message of ['state?.detail.value', 'state?.maybe?.value', 'state && state.detail.value']) {
    assert.match(reasonOf(check(message)[0]) ?? '', /handles the awaited rejection/, message);
  }
});

test('callbacks account for a private static health check that returns a status after a guarded read', () => {
  const source = `declare function count(): Promise<number>;
    class Monitor {
      private static readonly maximum = 10;
      private static async check() {
        let waiting: number;
        try { waiting = await count(); }
        catch (error) { return { message: 'unavailable', error }; }
        if (waiting > this.maximum) { return { message: 'delayed', waiting }; }
        return undefined;
      }
      static start() {
        setInterval(async () => {
          const problem = await this.check();
          if (problem) console.warn(problem);
        }, 1000);
      }
    }`;
  const [guarded] = callbackFindings(source);
  assert.match(reasonOf(guarded) ?? '', /handles the awaited rejection/);
  const [safeMessage] = callbackFindings(source.replace("message: 'delayed'", 'message: new Error("delayed")'));
  assert.match(reasonOf(safeMessage) ?? '', /handles the awaited rejection/);
  for (const unsafe of [
    source.replace('private static async', 'public static async'),
    source.replace('private static async check()', '@replace private static async check()'),
    source.replace('private static async check()', '@replace private static check = async () =>'),
    source
      .replace(
        'readonly maximum = 10;',
        'readonly maximum = 10; private static get detail(): string { throw Error(); }',
      )
      .replace("message: 'unavailable'", 'message: this.detail'),
    source.replace('private static async', 'private async').replace('static start', 'start'),
    source.replace('static start() {', 'static start() { this.check = async () => { throw Error(); };'),
    source.replace('static start() {', 'static start() { Reflect.set(this, "check", async () => { throw Error(); });'),
    source.replace(
      'static start() {',
      'static start() { Object.defineProperty(this, "check", { value: async () => { throw Error(); } });',
    ),
    source.replace('readonly maximum = 10;', 'readonly maximum: any = { valueOf() { throw Error(); } };'),
    source
      .replace(
        'readonly maximum = 10;',
        'readonly maximum = 10; private static detail: any = { toString() { throw Error(); } };',
      )
      .replace("message: 'delayed'", 'message: new Error(this.detail)'),
    source.replace('let waiting: number;', 'let waiting = await count();'),
    source.replace('return undefined;', 'return count();'),
    source.replace('return undefined;', 'throw Error();'),
    source.replace('return undefined;', 'await count();'),
    source.replace('waiting > this.maximum', '(await count()) > this.maximum'),
    source.replace('waiting > this.maximum', 'Boolean(waiting)'),
    source.replace('readonly maximum = 10;', 'get maximum(): number { throw Error(); }'),
    source
      .replace('readonly maximum = 10;', 'set maximum(value: number) { throw Error(); }')
      .replace('waiting > this.maximum', '(this.maximum = waiting)'),
    source
      .replace(
        'readonly maximum = 10;',
        'readonly maximum = 10; private static state: { value?: number } = Object.freeze({ value: 1 });',
      )
      .replace("message: 'delayed'", 'message: delete this.state.value'),
    source.replace("message: 'delayed'", 'message: JSON.stringify(waiting)'),
    source.replace("message: 'delayed'", 'message: new URL("bad")'),
    source.replace("return { message: 'unavailable', error };", 'throw error;'),
    source.replace("return { message: 'delayed', waiting };", 'return { then: count };'),
    source.replace('await this.check();', 'await this.check(); await count();'),
  ]) {
    const findings = callbackFindings(unsafe);
    assert.equal(findings.length, 1, unsafe);
    assert.equal(findings[0].contextualReason, undefined, unsafe);
  }
});

test('follows local recovery wrappers without crediting other callbacks or rejection paths', () => {
  const prelude = `declare function loadValue(value: string): Promise<string>;
    const recover = (url: string) => loadValue(url).catch(error => { console.error(error); });
    class Receiver {
      private read = async (key: string) => {
        try { return JSON.parse(await loadValue(key)); }
        catch (error) { window.alert("Invalid data"); console.error(error); return {type: "invalid"}; }
      };
      key = "room";
      listen() { app.on("frame", async () => { await this.read(this.key); }); }
    }
    app.on("link", async (url: string) => { await recover(url); });
  `;
  const guarded = callbackFindings(prelude);
  assert.ok(
    callbackFindings(prelude.replace('class Receiver', 'const Receiver = class')).every(
      (finding) => finding.contextualReason,
    ),
  );
  assert.equal(guarded.length, 2);
  assert.ok(guarded.every((finding) => reasonOf(finding)?.includes('handles the awaited rejection')));
  const checked = (source: string) => callbackFindings(source).filter((finding) => !finding.contextualReason);
  for (const unsafe of [
    prelude.replace('console.error(error); });', 'throw error; });'),
    prelude.replace('console.error(error); });', 'return Promise.reject(error); });'),
    prelude.replace('return {type: "invalid"};', 'return loadValue(key);'),
    prelude.replace('window.alert("Invalid data");', 'console.error(await loadValue(key));'),
    'declare function reportFailure(error: unknown): any; ' +
      prelude.replace('window.alert("Invalid data");', 'console.error(reportFailure(error));'),
    prelude.replace('return {type: "invalid"};', 'return {type: await loadValue(key)};'),
    prelude.replace('return JSON.parse(await loadValue(key));', 'return loadValue(key);'),
    prelude.replace('await recover(url);', 'await recover(url); await load();'),
    prelude.replace('await recover(url);', 'await recover(url); throw Error();'),
    prelude.replace('await recover(url);', 'await recover(url); return load();'),
    prelude.replace('Promise<string>;', '{ catch(handler: (error: unknown) => void): Promise<void> };'),
    prelude.replace('private read =', 'read ='),
    prelude.replace('listen() { app', 'listen() { this.read = async () => { throw Error(); }; app'),
    prelude.replace('listen() { app', 'listen() { this["read"] = async () => { throw Error(); }; app'),
    prelude.replace('listen() { app', 'listen() { Object.assign(this, {read: loadValue}); app'),
    prelude
      .replace('class Receiver', 'const Receiver = class')
      .replace('listen() { app', 'listen(overrides: object) { Object.assign(this, overrides); app'),
    prelude.replace('listen() { app', 'listen() { const alias: any = this; alias.read = loadValue; app'),
    prelude.replace(
      'listen() { app',
      'listen() { const alias = this; const key = "read"; alias[key] = async () => { throw Error(); }; app',
    ),
    prelude.replace(
      'listen() { app',
      'listen(key: string) { const alias = this; alias[key] = async () => { throw Error(); }; app',
    ),
    prelude +
      'class Other { read = loadValue; listen() { app.on("frame", async () => { await this.read("room"); }); } }',
    prelude.replace('await recover(url);', '{ const recover = loadValue; await recover(url); }'),
    prelude.replace('await recover(url);', 'await recover(getUrl());'),
  ]) {
    assert.equal(checked(unsafe).length, 1, unsafe);
  }
  assert.equal(
    checked(prelude.replace('listen() { app', 'listen() { Object.assign(this, {key: "new"}); app')).length,
    0,
  );
  assert.equal(
    checked(
      'declare function describeError(error: unknown): string; ' +
        prelude.replace('window.alert("Invalid data");', 'console.error(describeError(error));'),
    ).length,
    0,
  );
});

test('callback return analysis does not order initializers in another file by offset', onBundledEngine, (context) => {
  const source = `${header}
const recover = async () => { try { await load(); } catch { return undefined; } };
setTimeout(async () => { await recover(); return shared; });
setTimeout(async () => { await recover(); return text; });`;
  const { findings } = fixHelpers().scanWithFixes(
    context,
    { 'globals.ts': "const shared: object = {}; const text = 'ready';", 'app.ts': source },
    { tsconfig: { compilerOptions: { moduleDetection: 'legacy', target: 'ES2022' } } },
  );
  assert.deepEqual(
    findings.filter(({ ruleId }) => ruleId === CALLBACK_RULE).map(({ line }) => line),
    [5],
  );
});

test('a caught helper leaves independent failure paths in the callback visible', () => {
  const helpers = 'const recover = async () => { try { await load(); } catch { return undefined; } };';
  for (const work of [
    'throw Error();',
    'return load();',
    'const pending = load(); return pending;',
    'const pending: object = load(); return pending;',
    'const pending: {} = load(); return pending;',
    'const result = { then: () => { throw Error(); } }; return result;',
    'const result: any = {}; result.then = () => { throw Error(); }; return result;',
    'const result: unknown = load(); return result;',
    'return [canThrow()];',
    'return { then() { throw Error(); } };',
    'return { ok: canThrow() };',
    'try { throw Error(); } catch { await load(); }',
  ]) {
    const findings = callbackFindings(helpers + `setTimeout(async () => { await recover(); ${work} });`);
    assert.equal(findings.length, 1);
    assert.equal(findings[0].contextualReason, undefined);
  }
  assert.deepEqual(
    callbackFindings(helpers + 'setTimeout(async () => { await recover(); try { throw Error(); } catch {} });'),
    [],
  );
  for (const work of [
    'const count = 1; return { ok: true, count };',
    'return [];',
    'return [1, { ok: true }];',
    'const result = { ok: true }; return result;',
    'const result: object = { ok: true }; return result;',
  ]) {
    assert.deepEqual(callbackFindings(helpers + `setTimeout(async () => { await recover(); ${work} });`), [], work);
  }
});

test('offers no wrapping edit for a helper that already handles the rejection', onBundledEngine, (context) => {
  const [finding] = scan(
    context,
    `const recover = () => load().catch(error => { console.error(error); });
    setTimeout(async () => {
      await recover();
    }, 0);`,
  ).filter((item) => item.ruleId === CALLBACK_RULE);
  assert.match(reasonOf(finding), /handles the awaited rejection/);
  assert.equal(finding.fix, undefined);
});

test('a local recovery helper with an untyped return remains contextual', () => {
  const findings = callbackFindings(`
    declare function fetchResult(): Promise<any>;
    async function recover(): Promise<string | undefined> {
      try { const untyped = await fetchResult(); return untyped; }
      catch { return undefined; }
    }
    setTimeout(async () => { await recover(); }, 0);
  `);
  assert.deepEqual(
    findings.map(({ line, column }) => [line, column]),
    [[9, 16]],
  );
  assert.match(reasonOf(findings[0]), /returned value is untyped/);
});

test('an untyped recovery result remains visible alongside a guarded helper in either order', () => {
  for (const awaits of ['await guarded(); await declared();', 'await declared(); await guarded();']) {
    const findings = callbackFindings(`
      declare function loadUntyped(): Promise<any>;
      const guarded = () => load().catch(error => console.error(error));
      async function declared(): Promise<string | undefined> {
        try { const value = await loadUntyped(); return value; } catch { return undefined; }
      }
      setTimeout(async () => { ${awaits} });
    `);
    assert.equal(findings.length, 1);
    assert.match(reasonOf(findings[0]), /returned value is untyped/);
  }
});

const unguardedRoute = `app.get('/users', async (req, res) => {
  const users = await load();
  res.json(users);
});
`;

test('reports an Express 4 async route handler without try/catch or next', onBundledEngine, (context) => {
  const findings = routeFindings(context, unguardedRoute);
  assert.equal(findings.length, 1);
  assert.equal(findings[0].line, 3);
  assert.equal(findings[0].contextualReason, undefined);
  assert.match(findings[0].message, /next\(error\)/);
});

test('reports router.use and handlers after middleware arguments', () => {
  const findings = lintedRouteFindings(
    `import 'express';
declare const router: any;
declare const auth: any;
router.use(async (req, res) => {
  await load();
});
router.post('/x', auth, async function (request, response) {
  response.send(await load());
});
`,
  );
  assert.equal(findings.length, 2);
});

test('stays silent on Express 5', onBundledEngine, (context) => {
  assert.equal(routeFindings(context, unguardedRoute, { express: '^5.0.1' }).length, 0);
});

test('an unknown Express version is a contextual finding', () => {
  const findings = lintedRouteFindings("import 'express';\n" + unguardedRoute);
  assert.equal(findings.length, 1);
  assert.match(reasonOf(findings[0]), /Express version/);
});

test('stays silent on an app with no sign of Express', () => {
  assert.deepEqual(lintedRouteFindings(unguardedRoute), []);
});

test('Express route detection ignores comments, strings and locally shadowed require calls', () => {
  for (const preamble of [
    "import fastify from 'fastify'; // previously imported from 'express'",
    `import { Hono } from 'hono'; const example = "require('express')";`,
    "function example(require: any) { require('express'); }",
  ]) {
    assert.deepEqual(lintedRouteFindings(preamble + '\n' + unguardedRoute), [], preamble);
  }
});

test('Express route detection recognizes parsed static, CommonJS and dynamic imports', () => {
  for (const preamble of [
    "import express from 'express';",
    "import express = require('express');",
    "const express = require /* server */ ('express');",
    "const express = await import('express');",
  ]) {
    assert.equal(lintedRouteFindings(preamble + '\n' + unguardedRoute).length, 1, preamble);
  }
});

test('stays silent when the project depends on another framework only', onBundledEngine, (context) => {
  const fastifyManifest = JSON.stringify({ name: 'fixture', dependencies: { fastify: '^4.0.0' } });
  const findings = routeFindings(context, unguardedRoute, { express: '', extra: { 'package.json': fastifyManifest } });
  assert.deepEqual(findings, []);
});

test(
  'recognises a router typed by the Express typings when no manifest or import names express',
  onBundledEngine,
  (context) => {
    const routerTypings = (packageName: string) => ({
      [`node_modules/${packageName}/index.d.ts`]:
        'export interface Router { get(path: string, handler: (req: any, res: any) => void): void }\n',
    });
    const typedRoute = (moduleName: string) => `import type { Router } from '${moduleName}';
declare const router: Router;
${unguardedRoute.replace('app.get', 'router.get')}`;
    const expressTyped = routeFindings(context, typedRoute('express-serve-static-core'), {
      express: '',
      extra: routerTypings('@types/express-serve-static-core'),
    });
    assert.equal(expressTyped.length, 1);
    const otherTyped = routeFindings(context, typedRoute('other-router'), {
      express: '',
      extra: routerTypings('other-router'),
    });
    assert.deepEqual(otherTyped, []);
  },
);

test('reads the installed Express major when the declared range names none', onBundledEngine, (context) => {
  const installed = (version: string): FileMap => ({
    'node_modules/express/package.json': JSON.stringify({ name: 'express', version }),
  });
  assert.deepEqual(routeFindings(context, unguardedRoute, { express: '>=4 <6', extra: installed('5.1.0') }), []);
  const express4 = routeFindings(context, unguardedRoute, { express: 'workspace:*', extra: installed('4.21.2') });
  assert.equal(express4.length, 1);
  assert.equal(express4[0].contextualReason, undefined);
});

test('ignores guarded, next-taking, await-free and wrapped handlers', () => {
  const findings = lintedRouteFindings(
    `declare function asyncHandler(fn: any): any;
app.get('/a', async (req, res) => {
  try {
    res.json(await load());
  } catch (error) {
    res.status(500).end();
  }
});
app.get('/b', async (req, res, next) => {
  res.json(await load());
});
app.get('/c', async (req, res) => {
  res.json({ ok: true });
});
app.get('/d', asyncHandler(async (req, res) => {
  res.json(await load());
}));
app.get('/e', async (req, res) => {
  res.json(await load().catch(() => []));
});
app.get('/f', async (ctx) => {
  ctx.body = await load();
});
app.get('/g', async (req, res) => {
  try { res.json(await load()); } catch { await Promise.resolve(); res.status(500).end(); }
});
`,
  );
  assert.deepEqual(findings, []);
});

test('express-async-handler protects only the wrapped route', onBundledEngine, (context) => {
  const source = `import asyncHandler from 'express-async-handler';
app.get('/safe', asyncHandler(async (req, res) => { res.json(await load()); }));
${unguardedRoute}`;
  assert.deepEqual(
    routeFindings(context, source).map(({ line }) => line),
    [5],
  );
});

test('prerelease Express dependencies use their declared major', onBundledEngine, (context) => {
  assert.deepEqual(routeFindings(context, unguardedRoute, { express: '^5.0.0-beta.3' }), []);
  const express4 = routeFindings(context, unguardedRoute, { express: '^4.18.0-beta.1' });
  assert.equal(express4.length, 1);
  assert.equal(express4[0].contextualReason, undefined);
});

test('stays silent when express-async-errors is imported anywhere in the program', onBundledEngine, (context) => {
  const findings = routeFindings(context, unguardedRoute, {
    extra: { 'server.ts': "import 'express-async-errors';\nexport {};\n" },
  });
  assert.equal(findings.length, 0);
});

test('mentions of express-async-errors do not load the patch', onBundledEngine, (context) => {
  for (const text of [
    "// import 'express-async-errors'",
    "export const name = 'express-async-errors';",
    "import type { Patch } from 'express-async-errors';",
  ]) {
    assert.equal(routeFindings(context, unguardedRoute, { extra: { 'server.ts': text } }).length, 1);
  }
  assert.equal(
    routeFindings(context, unguardedRoute, { extra: { 'server.ts': "require('express-async-errors');" } }).length,
    0,
  );
});

test('the route fix adds next and forwards the error', onBundledEngine, (context) => {
  const [finding] = routeFindings(context, unguardedRoute);
  assert.equal(fixHelpers().requireFix(finding).requiresReview, true);
  const { before, after } = fixHelpers().requireOnlyChange(finding);
  assert.equal(before, "app.get('/users', async (req, res) => {\n  const users = await load();\n  res.json(users);");
  assert.equal(
    after,
    [
      "app.get('/users', async (req, res, next) => {",
      '  try {',
      '    const users = await load();',
      '    res.json(users);',
      '  } catch (error) {',
      '    next(error);',
      '  }',
    ].join('\n'),
  );
});

test('route edits skip unusual parameters and existing next bindings', onBundledEngine, (context) => {
  const routes = ['req, ...res', 'req, res?', 'req, res = {}'].map((parameters) =>
    unguardedRoute.replace('req, res', parameters),
  );
  routes.push(unguardedRoute.replace('const users', 'const next = 1;\n  const users'));
  const findings = routeFindings(context, routes.join('\n'));
  assert.equal(findings.length, routes.length);
  for (const finding of findings) assert.equal(finding.fix, undefined);
});

test('reports async callbacks given to emitters, timers, nextTick and cron', () => {
  const findings = callbackFindings(`declare const socket: any;
declare const cron: any;
socket.on('message', async (message: string) => {
  await load();
});
setTimeout(async () => {
  await load();
}, 1000);
process.nextTick(async () => {
  await load();
});
cron.schedule('* * * * *', async () => {
  for await (const line of [load()]) console.log(line);
});
`);
  assert.equal(findings.length, 4);
});

test('ignores guarded, await-free and non-async callbacks', () => {
  const findings = callbackFindings(`declare const emitter: any;
emitter.on('a', async () => {
  try {
    await load();
  } catch (error) {
    console.error(error);
  }
});
emitter.once('b', async () => {
  console.log('no await');
});
setInterval(() => {
  load().catch(console.error);
}, 1000);
emitter.on('c', async () => {
  const run = async () => await load();
  run().catch(console.error);
});
`);
  assert.deepEqual(findings, []);
});

test('ignores a visitor registered under a predicate, which its traversal awaits', () => {
  const findings = callbackFindings(`interface Visitor {
  on(predicate: (key: string) => boolean, handler: (key: string) => Promise<void>): Visitor;
}
declare const visitor: Visitor;
declare const emitter: any;
const isPopulate = (key: string) => key === 'populate';
visitor
  .on((key) => key === 'filters', async () => {
    await load();
  })
  .on(isPopulate, async () => {
    await load();
  });
emitter.on('populate', async () => {
  await load();
});
`);
  assert.deepEqual(
    findings.map(({ line }) => line),
    [16],
  );
});

test('ignores a worker thread message handler, whose crash the parent receives as an error event', () => {
  const worker = `declare const require: any;
const { parentPort } = require('node:worker_threads');
parentPort.on('message', async () => {
  await load();
});
`;
  assert.deepEqual(callbackFindings(worker), []);
  const unrelated = `declare const parentPort: any;
parentPort.on('message', async () => {
  await load();
});
`;
  assert.equal(callbackFindings(unrelated).length, 1);
});

test('the callback fix logs with console.error, or a visible logger binding', onBundledEngine, (context) => {
  const source = `setTimeout(async () => {
  await load();
}, 1000);
`;
  const [plain] = scan(context, source).filter((finding) => finding.ruleId === CALLBACK_RULE);
  assert.equal(fixHelpers().requireFix(plain).requiresReview, true);
  const fallback = ['try {', '  await load();', '} catch (error) {', '  globalThis.console.error(error);', '}'].join(
    '\n',
  );
  const guarded = [
    'try {',
    '  await load();',
    '} catch (error) {',
    '  try {',
    '    await logger.error(error);',
    '  } catch {',
    '    globalThis.console.error(error);',
    '  }',
    '}',
  ].join('\n');
  assert.equal(fixHelpers().requireOnlyChange(plain).after, fallback);
  const preview = (prefix: string) => {
    const [item] = scan(context, prefix + '\n' + source).filter((f) => f.ruleId === CALLBACK_RULE);
    return fixHelpers().requireOnlyChange(item).after;
  };
  for (const prefix of [
    'declare const logger: any;',
    "import { logger } from './log'; logger.error('ready');",
    'const logger = console; function other(logger: any) { logger.error("ready"); }',
    'const logger = console; { const logger = 42; }',
  ])
    assert.equal(preview(prefix), guarded, prefix);
  for (const prefix of [
    'class Worker { logger = console; }',
    'const options = { logger: console };',
    'function elsewhere(logger: any) { logger.error(1); }',
    "import type { logger } from './types';",
    "import { logger } from './log'; function other(logger: any) { logger.error(1); }",
    'const logger = 42;',
    'const logger: any = null; logger?.error("ready");',
    'const logger = Math.random() ? console : null; if (logger) logger.error("ready");',
    'function unrelated(console: string) {}',
    'class Worker { console() {} }',
    '{ const console = null; }',
    'try {} catch (console) {}',
  ])
    assert.equal(preview(prefix), fallback, prefix);
  for (const start of [
    'function run(console: string) {',
    'function run(globalThis: string) {',
    'function run() { if (true) { var console = null; }',
    'function run() { eval("var console = null");',
    'try {} catch (console) {',
    'with ({console: null}) {',
  ]) {
    const [item] = scan(context, start + '\n' + source + '}').filter((f) => f.ruleId === CALLBACK_RULE);
    assert.ok(item, start);
    assert.equal(item.fix, undefined, start);
  }
});

test(
  'the callback fix handles missing, throwing and rejecting loggers without losing the original error',
  onBundledEngine,
  (context) => {
    const [item] = scan(
      context,
      'declare const logger: any;\nsetTimeout(async () => {\n  await load();\n}, 0);\n',
    ).filter((f) => f.ruleId === CALLBACK_RULE);
    const body = fixHelpers().requireOnlyChange(item).after;
    const result = spawnSync(
      process.execPath,
      [
        '--input-type=module',
        '-e',
        `
    const load = async () => { throw 'original'; };
    const run = async (logger) => { ${body} };
    const bad = () => { throw new Error('logger failed'); };
    await run(undefined);
    await run({ error: 42 });
    await run({ get error() { bad(); } });
    await run({ error: bad });
    await run({ error: async () => bad() });
    let reads = 0;
    const sink = { get error() {
      reads++;
      return function (value) { if (this === sink) console.log(value); };
    }};
    await run(sink);
    console.log(reads);
  `,
      ],
      { encoding: 'utf8' },
    );
    assert.equal(result.status, 0, result.stderr);
    assert.deepEqual(result.stdout.trim().split(/\r?\n/), ['original', '1']);
    assert.deepEqual(result.stderr.trim().split(/\r?\n/), Array(5).fill('original'));
  },
);

test(
  'the callback fix is withheld when trailing statements need an explicit failure policy',
  onBundledEngine,
  (context) => {
    const source = `declare function exit(code: number): void;
declare function markReady(): void;
process.on('SIGINT', async () => {
  await load();
  exit(130);
});
process.on('message', async () => {
  await load();
  markReady();
});
setTimeout(async () => {
  await load();
  throw new Error('failed after load');
}, 1000);
setInterval(async () => {
  interface State { ready: boolean }
  type CurrentState = State;
  await load();
  const state: CurrentState = { ready: true };
}, 1000);
`;
    const findings = scan(context, source).filter((item) => item.ruleId === CALLBACK_RULE);
    assert.equal(findings.length, 4);
    for (const finding of findings) assert.equal(finding.fix, undefined);
  },
);

test(
  'the callback fix is withheld when a later statement reads a binding the try would scope',
  onBundledEngine,
  (context) => {
    const source = `declare function use(value: string): void;
process.on('message', async () => {
  const value = await load();
  use(value);
});
setTimeout(async () => {
  const value = await load();
  use(value);
  await load();
}, 1000);
`;
    const [scoped, wholeBody] = scan(context, source).filter((item) => item.ruleId === CALLBACK_RULE);
    assert.equal(scoped.fix, undefined);
    assert.match(
      fixHelpers().requireOnlyChange(wholeBody).after,
      /^try \{\n {2}const value = await load\(\);\n {2}use\(value\);\n {2}await load\(\);\n\} catch/,
    );
  },
);
