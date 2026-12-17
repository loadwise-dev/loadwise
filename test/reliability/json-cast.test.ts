import assert from 'node:assert/strict';
import test from 'node:test';
import { checkBoundaryAccess } from '../../lib/reliability/boundary-access.js';
import { analyzeFile } from '../../lib/reliability/analyze.js';
import { withProgram } from '../performance/helpers.js';

const nativeFixture =
  process.env.PERF_CHECK_TEST_NATIVE === '1' ? await import('../performance/native-fixture.js') : undefined;

function casts(source: string): { line?: number; level: string }[] {
  const findings = nativeFixture
    ? nativeFixture.withNativeFixture('main.ts', { 'main.ts': source }, analyzeFile)
    : withProgram(source, {}, analyzeFile);
  return findings
    .filter(({ ruleId }) => ruleId === 'unchecked-json-cast')
    .map(({ line, contextualReason }) => ({ line, level: contextualReason ? 'contextual' : 'default' }));
}

test('a response field used as a string after only a nullish fallback is unchecked', () => {
  const source = `async function read(response: Response) {
    const data = (await response.json()) as { errors?: { message: string }[] };
    const message = data?.errors?.[0]?.message ?? '';
    if (message.includes('duplicate')) return true;
  }`;
  assert.deepEqual(casts(source), [{ line: 2, level: 'default' }]);
  assert.deepEqual(casts(source.replace('if (message.', 'if (typeof message === "string" && message.')), [
    { line: 2, level: 'contextual' },
  ]);
});

test('unsafe string calls survive unrelated statements, chained calls and either fallback form', () => {
  const source = `async function read(response: Response, text: string) {
    let data = (await response.json()) as { message?: string };
    audit();
    const message = data.message ?? '';
    audit();
    return message.trim().includes('duplicate');
  }`;
  const expected = [{ line: 2, level: 'default' }];
  for (const input of [source, source.replace('(await response.json())', 'JSON.parse(text)')]) {
    assert.deepEqual(casts(input), expected);
    assert.deepEqual(casts(input.replace("?? ''", "|| ''")), expected);
    assert.deepEqual(casts(input.replace('return message.trim()', 'const match = message')), expected);
    assert.deepEqual(casts(input.replace('return message.trim()', 'message')), expected);
    assert.deepEqual(
      casts(input.replace("return message.trim().includes('duplicate');", 'log(message.trim());')),
      expected,
    );
  }
});

test('field promotion requires an unguarded call on the original cast value', () => {
  const source = `async function read(response: Response) {
    let data = (await response.json()) as { message?: string };
    const message = data.message ?? '';
    return message.trim();
  }`;
  for (const candidate of [
    source.replace('const message', 'data = { message: "safe" }; const message'),
    source.replace('const message', 'const trusted = (data = { message: "safe" }); const message'),
    source.replace('const message', 'data.message = "safe"; const message'),
    source.replace('const message', 'let message').replace('return message', 'message = "safe"; return message'),
    source.replace('return message', 'if (typeof message !== "string") return; return message'),
    source.replace('return message', 'return typeof message === "string" && message'),
    source.replace('return message', 'return typeof message !== "string" || message'),
    source.replace('return message', 'return () => message'),
    source.replace('return message.trim();', '{ const message = "safe"; return message.trim(); }'),
  ])
    assert.deepEqual(casts(candidate), [{ line: 2, level: 'contextual' }], candidate);
});

test('direct fallback calls account for static members and writes to distinct fields', () => {
  const source = `function read(text: string, active: boolean, key: string) {
    const data = JSON.parse(text) as { message?: string; status?: number };
    const message = data.message ?? '';
    return message.trim();
  }`;
  for (const candidate of [
    source.replace('const message', 'data.status = 1; const message'),
    source.replace('const message', "data['status'] = 1; const message"),
    source.replace('message.trim()', "message['trim']()"),
    source.replace('message.trim()', "message.split(',')"),
    source.replace('message.trim()', "message.replace('a', 'b')"),
    source.replace('return message', 'return (() => message').replace('trim();', 'trim())();'),
    source.replace('const message', 'if (active) { const message').replace('trim();', 'trim(); }'),
    source
      .replace('const message', 'if (typeof data.message === "number") { const message')
      .replace('trim();', 'trim(); }'),
    source.replace('return message', 'const isString = typeof key === "string"; if (isString) return message'),
  ])
    assert.deepEqual(casts(candidate), [{ line: 2, level: 'default' }], candidate);
  for (const candidate of [
    source.replace('const message', "data['message'] = 'safe'; const message"),
    source.replace('const message', "data[key] = 'safe'; const message"),
    source.replace('message.trim()', 'message[key]()'),
    source.replace('message.trim()', 'message.toString()'),
    source.replace('return message', 'return function* () { return message').replace('trim();', 'trim(); }();'),
    source
      .replace('const message', 'if (typeof data.message === "string") { const message')
      .replace('trim();', 'trim(); }'),
  ])
    assert.deepEqual(casts(candidate), [{ line: 2, level: 'contextual' }], candidate);
});

test('a stable boolean guard protects the fallback used by a string call', () => {
  const source = `function read(text: string) {
    const data = JSON.parse(text) as { message?: string };
    const message = data.message ?? '';
    const isString = typeof message === 'string';
    if (isString) return message.trim();
  }`;
  for (const candidate of [
    source,
    source.replace('if (isString)', 'if (!isString) return;'),
    source.replace('if (isString) return', 'return isString &&'),
    source.replace('if (isString) return message.trim();', 'return isString ? message.trim() : "";'),
  ])
    assert.deepEqual(casts(candidate), [{ line: 2, level: 'contextual' }], candidate);
  assert.deepEqual(
    casts(source.replace('const isString', 'let isString').replace('if (isString)', 'isString = true; if (isString)')),
    [{ line: 2, level: 'default' }],
  );
});

test('custom string predicates protect only their checked argument', () => {
  const source = `function read(raw: string, other: unknown) {
    const data = JSON.parse(raw) as { message?: string };
    const message = data.message ?? '';
    function isString(value: unknown): value is string { return typeof value === 'string'; }
    if (isString(message)) return message.trim();
  }`;
  for (const candidate of [
    source,
    source.replace('if (isString(message))', 'if (!isString(message)) return;'),
    source.replace(': value is string', ''),
    source.replace(': value is string', '').replace('return typeof value', 'return other && typeof value'),
    source.replace(': value is string', '').replace("=== 'string'", "=== 'string' && value.length > 0"),
    source.replace(
      "function isString(value: unknown): value is string { return typeof value === 'string'; }",
      "const isString = (value: unknown) => typeof value === 'string';",
    ),
    source
      .replace('isString(value:', 'isString(label: string, value:')
      .replace('isString(message)', 'isString("msg", message)'),
  ])
    assert.deepEqual(casts(candidate), [{ line: 2, level: 'contextual' }], candidate);
  for (const candidate of [
    source.replace('isString(message)', 'isString(other)'),
    source.replace(': value is string', '').replace("=== 'string'", "=== 'string' || value !== null"),
    source.replace('if (isString(message))', 'if (!isString(message))'),
    source.replace("value is string { return typeof value === 'string';", 'boolean { return true;'),
    source.replace(
      "value is string { return typeof value === 'string';",
      "value is number { return typeof value === 'number';",
    ),
  ])
    assert.deepEqual(casts(candidate), [{ line: 2, level: 'default' }], candidate);
});

test('sibling fallback names do not share method calls across block scopes', () => {
  const source = `function read(raw: string) {
    const data = JSON.parse(raw) as { message?: string };
    { const message = data.message ?? ''; log(message); }
    { const message = 'safe'; log(message.trim()); }
  }`;
  assert.deepEqual(casts(source), [{ line: 2, level: 'contextual' }]);
  assert.deepEqual(casts(source.replace("'safe'", "data.message ?? ''")), [{ line: 2, level: 'default' }]);
});

test('only an unconditional string assertion on the fallback protects later method calls', () => {
  const source = `function read(raw: string, other: unknown, active: boolean) {
    const data = JSON.parse(raw) as {message?: string};
    const message = data.message ?? '';
    function check(value: unknown): asserts value is string { if(typeof value !== 'string') throw new Error(); }
    check(message);
    return message.trim();
  }`;
  const property = source
    .replace('const message =', 'check(data.message); const message =')
    .replace('check(message);', '');
  assert.deepEqual(casts(property), [{ line: 2, level: 'contextual' }]);
  assert.deepEqual(casts(property.replace('check(data.message)', 'check(data.other)')), [
    { line: 2, level: 'default' },
  ]);
  const alternate = source.replace('check(value:', 'check(label: unknown, value:');
  for (const candidate of [
    source,
    alternate.replace('check(message)', 'check(other, message)'),
    source.replace('return message.trim()', 'if (active) return message.trim()'),
  ])
    assert.deepEqual(casts(candidate), [{ line: 2, level: 'contextual' }], candidate);
  for (const candidate of [
    source.replace('check(message)', 'check(other)'),
    source.replace('check(message)', 'if(active) check(message)'),
    source.replace('check(message)', 'check?.(message)'),
    source.replace('check(message)', 'try { check(message); } catch {}'),
    source.replace('check(message)', 'message.trim(); check(message)'),
    source.replace('asserts value is string', 'asserts value is number'),
    source.replace('asserts value is string', 'asserts value'),
    source.replace('asserts value is string', 'void'),
    source
      .replace('asserts value is string', 'value is string')
      .replace("if(typeof value !== 'string') throw new Error();", "return typeof value === 'string';"),
    alternate.replace('check(message)', 'check(message, other)'),
  ])
    assert.deepEqual(casts(candidate), [{ line: 2, level: 'default' }], candidate);
});

test('a preceding string write through a direct const alias replaces only that field', () => {
  const source = `function read(raw: string, active: boolean) {
    const data = JSON.parse(raw) as { message?: string; other?: string };
    const alias = data;
    alias.message = 'safe';
    const message = data.message ?? '';
    return message.trim();
  }`;
  assert.deepEqual(casts(source), [{ line: 2, level: 'contextual' }]);
  assert.deepEqual(casts(source.replace('alias.message', "alias['message']")), [{ line: 2, level: 'contextual' }]);
  for (const candidate of [
    source.replace('alias.message', 'alias.other'),
    source.replace('alias.message', 'if (active) alias.message'),
    source.replace('const alias = data;', 'const alias = { ...data };'),
    source.replace('const alias = data;', 'let alias = data; alias = {};'),
    source.replace("'safe'", 'getValue()'),
    source.replace("alias.message = 'safe';", "alias.message = 'safe'; alias.message = getValue();"),
  ])
    assert.deepEqual(casts(candidate), [{ line: 2, level: 'default' }], candidate);
});

test('unchecked-json-cast reports request bodies as default and other JSON as contextual', () => {
  const source = `
    interface Order { id: string }
    export function create(req: { body: unknown }) { return req.body as Order; }
    export async function post(request: Request) { return (await request.json()) as Order; }
    export function lambda(event: { body: string }) { return JSON.parse(event.body) as Order; }
    export function read(text: string) { return JSON.parse(text) as Order[]; }
    export async function fetchOrder(response: Response) { return (await response.json()) as Order; }
    export function load(response: Response) { return response.json() as Promise<Order>; }
    export async function generic<T>(response: Response) { return (await response.json()) as T; }
    export async function local() { const req = await fetch('/orders'); return (await req.json()) as Order; }
  `;
  assert.deepEqual(casts(source), [
    { line: 3, level: 'default' },
    { line: 4, level: 'default' },
    { line: 5, level: 'default' },
    { line: 6, level: 'contextual' },
    { line: 7, level: 'contextual' },
    { line: 8, level: 'contextual' },
    { line: 9, level: 'contextual' },
    { line: 10, level: 'contextual' },
  ]);
});

test('unchecked-json-cast requires a guard on the actual value and follows a const alias', () => {
  const source = `
    interface User { id: string }
    function unrelated(req: Request, date: string) { parseDate(date); return req.body as User; }
    async function read(response: Response) { const raw = await response.json(); return raw as User; }
    function checked(req: Request) { assertUser(req.body); return req.body as User; }
    function alias(text: string) { const raw = JSON.parse(text); assertUser(raw); return raw as User; }
    function shadow(text: string) { const raw = JSON.parse(text); { const raw = other; assertUser(raw); } return raw as User; }
    function nested(req: Request) { function unused() { assertUser(req.body); } return req.body as User; }
    function mutable(text: string) { let raw = JSON.parse(text); raw = known; return raw as User; }
    function checkedAlias(req: Request) { assertUser(req.body); const raw = req.body; return raw as User; }
  `;
  assert.deepEqual(casts(source), [
    { line: 3, level: 'default' },
    { line: 4, level: 'contextual' },
    { line: 7, level: 'contextual' },
    { line: 8, level: 'default' },
  ]);
});

test('a guard inside a case body cannot validate the case expression', () => {
  const source = `function check(req: Request) {
    switch (value) {
      case req.body as User:
        if (typeof req.body !== 'object') return;
        break;
    }
  }`;
  assert.deepEqual(casts(source), [{ line: 3, level: 'default' }]);
});

test('unchecked-json-cast leaves validated values and unclaimed targets alone', () => {
  const source = `
    interface Order { id: string }
    declare const OrderSchema: { parse(value: unknown): Order };
    declare function isOrder(value: unknown): value is Order;
    export function create(req: { body: unknown }) { const order = req.body as Order; return OrderSchema.parse(order); }
    export function guarded(text: string) { const order = JSON.parse(text) as Order; return isOrder(order) ? order : undefined; }
    export function raw(text: string) { return JSON.parse(text) as unknown; }
    export function record(text: string) { return JSON.parse(text) as Record<string, unknown>; }
    export function label(text: string) { return JSON.parse(text) as string; }
    export function count(text: string) { return parseInt(text) as number; }
    export function binary(req: { body: unknown }) { if (typeof req.body === 'string') return req.body as string | Uint8Array; }
    export function clone(order: Order) { return JSON.parse(JSON.stringify(order)) as Order; }
    export function partial(text: string) { return JSON.parse(text) as Partial<Order>; }
    export function loose(event: { body: unknown }) { return event.body as { id?: unknown } | null; }
  `;
  assert.deepEqual(casts(source), []);
});

test('unchecked-json-cast does not count built-in number checks, parsers or comparisons as validation', () => {
  const source = `
    import path from 'node:path';
    interface Order { amount: number; id: string }
    export function nan(text: string) { const order = JSON.parse(text) as Order; if (isNaN(order.amount)) return 0; return order.amount; }
    export function finite(text: string) { const order = JSON.parse(text) as Order; return Number.isFinite(order.amount); }
    export function date(text: string) { const order = JSON.parse(text) as Order; return Date.parse(order.id); }
    export function same(text: string) { const order = JSON.parse(text) as Order; return Object.is(order, null); }
    export function file(text: string) { const order = JSON.parse(text) as Order; return path.parse(order.id); }
    export function globalDate(text: string) { const order = JSON.parse(text) as Order; return globalThis.Date.parse(order.id); }
    export function globalObject(text: string) { const order = JSON.parse(text) as Order; return globalThis.Object.is(order, null); }
  `;
  assert.deepEqual(
    casts(source).map(({ line }) => line),
    [4, 5, 6, 7, 8, 9, 10],
  );
  const shadowed = `
    interface Order { amount: number; id: string }
    function isNaN(value: unknown): value is Order { return value !== null; }
    export function own(text: string) { const order = JSON.parse(text) as Order; return isNaN(order); }
  `;
  assert.deepEqual(casts(shadowed), []);
});

test('unchecked-json-cast distinguishes named Node built-ins from validators and shadowing parameters', () => {
  const source = `
    import { parse, isAbsolute, parse as parsePath } from 'node:path';
    import { parseOrder } from './validators';
    interface Order { id: string }
    export function file(text: string) { const order = JSON.parse(text) as Order; return parse(order.id); }
    export function absolute(text: string) { const order = JSON.parse(text) as Order; return isAbsolute(order.id); }
    export function aliased(text: string) { const order = JSON.parse(text) as Order; return parsePath(order.id); }
    export function validated(text: string) { const order = JSON.parse(text) as Order; return parseOrder(order); }
    export function shadowed(text: string, parsePath: (value: unknown) => Order) { return parsePath(JSON.parse(text) as Order); }
  `;
  assert.deepEqual(
    casts(source).map(({ line }) => line),
    [5, 6, 7],
  );
});

test('unchecked-json-cast ignores global number predicates and destructured Node helpers', () => {
  const source = `
    const { parse, isAbsolute, parse: parsePath } = require('node:path');
    interface Order { id: string; amount: number }
    export function file(text: string) { const order = JSON.parse(text) as Order; return parse(order.id); }
    export function absolute(text: string) { const order = JSON.parse(text) as Order; return isAbsolute(order.id); }
    export function aliased(text: string) { const order = JSON.parse(text) as Order; return parsePath(order.id); }
    export function nan(text: string) { const order = JSON.parse(text) as Order; return globalThis.isNaN(order.amount); }
    export function finite(text: string) { const order = JSON.parse(text) as Order; return globalThis.isFinite(order.amount); }
  `;
  assert.deepEqual(
    casts(source).map(({ line }) => line),
    [4, 5, 6, 7, 8],
  );
});

test('unchecked-json-cast follows stable aliases of built-in receivers but respects shadowing', () => {
  const source = `
    import path from 'node:path';
    interface Order { id: string; amount: number }
    const N = Number, D = Date, files = path;
    export function number(text: string) { const order = JSON.parse(text) as Order; return N.isFinite(order.amount); }
    export function date(text: string) { const order = JSON.parse(text) as Order; return D.parse(order.id); }
    export function file(text: string) { const order = JSON.parse(text) as Order; return files.parse(order.id); }
    export function schema(text: string, Date: {parse(input: unknown): Order}) { const local = Date; return local.parse(JSON.parse(text) as Order); }
  `;
  assert.deepEqual(
    casts(source).map(({ line }) => line),
    [5, 6, 7],
  );
});

test('a destructured Node path receiver cannot validate a request body', () => {
  const source = `
    declare function require(name: 'node:path'): { posix: { parse(input: string): unknown } };
    const { posix } = require('node:path');
    export function read(req: {body: any}) { posix.parse(req.body); return req.body.user.email; }
  `;
  const findings = withProgram(source, {}, (program, file) =>
    checkBoundaryAccess(file, 'main.ts', program.getTypeChecker()),
  );
  assert.deepEqual(
    findings.map(({ line }) => line),
    [4],
  );
});

test('unchecked-json-cast accepts route middleware or a route schema that validates the body', () => {
  const source = `
    interface Order { id: string }
    declare const router: { post(...args: unknown[]): void };
    declare const fastify: { post(...args: unknown[]): void; route(options: object): void };
    declare function validate(schema: unknown): unknown;
    declare function celebrate(schema: unknown): unknown;
    declare function body(field: string): { isString(): unknown };
    declare const schema: unknown;
    router.post('/', validate(schema), (req: { body: unknown }) => req.body as Order);
    router.post('/', celebrate({ body: schema }), (req: { body: unknown }) => req.body as Order);
    router.post('/', [body('id').isString()], (req: { body: unknown }) => req.body as Order);
    fastify.post('/', { schema: { body: schema } }, (request: { body: unknown }) => request.body as Order);
    fastify.route({ method: 'POST', schema: { body: schema }, handler: (request: { body: unknown }) => request.body as Order });
  `;
  assert.deepEqual(casts(source), []);
  const staticForms = `
    interface Order { id: string }
    declare const fastify: { post(...args: unknown[]): void };
    declare const body: unknown;
    fastify.post('/', { schema: { body } }, (request: { body: unknown }) => request.body as Order);
    fastify.post('/', { 'schema': { 'body': body } }, (request: { body: unknown }) => request.body as Order);
    fastify.post('/', { "schema": { "body": body } }, (request: { body: unknown }) => request.body as Order);
  `;
  assert.deepEqual(casts(staticForms), []);
  const sharedSchema = `
    interface Order { id: string }
    declare const fastify: { post(...args: unknown[]): void };
    declare const OrderBody: unknown;
    const schema = { body: OrderBody };
    fastify.post('/', { schema }, (request: { body: unknown }) => request.body as Order);
  `;
  assert.deepEqual(casts(sharedSchema), []);
  const unrelatedShadow = `
    interface Order { id: string }
    declare const fastify: { post(...args: unknown[]): void };
    declare const OrderBody: unknown;
    const schema = { body: OrderBody };
    function unrelated(schema: unknown) {}
    fastify.post('/', { schema }, (request: { body: unknown }) => request.body as Order);
  `;
  assert.deepEqual(casts(unrelatedShadow), []);
  const shadowedByParameter = `
    interface Order { id: string }
    declare const fastify: { post(...args: unknown[]): void };
    declare const OrderBody: unknown;
    const schema = { body: OrderBody };
    function register(schema: unknown) {
      fastify.post('/', { schema }, (request: { body: unknown }) => request.body as Order);
    }
  `;
  assert.deepEqual(casts(shadowedByParameter), [{ line: 7, level: 'default' }]);
  const querystringOnly = `
    interface Order { id: string }
    declare const fastify: { post(...args: unknown[]): void };
    declare const querystring: unknown;
    const schema = { querystring };
    fastify.post('/', { schema }, (request: { body: unknown }) => request.body as Order);
    fastify.post('/', { 'schema': { querystring } }, (request: { body: unknown }) => request.body as Order);
  `;
  assert.deepEqual(casts(querystringOnly), [
    { line: 6, level: 'default' },
    { line: 7, level: 'default' },
  ]);
  const unvalidated = `
    interface Order { id: string }
    declare const router: { post(...args: unknown[]): void };
    declare function auth(): unknown;
    declare const schema: unknown;
    router.post('/', auth(), (req: { body: unknown }) => req.body as Order);
    router.post('/', { schema: { querystring: schema } }, (req: { body: unknown }) => req.body as Order);
  `;
  assert.deepEqual(casts(unvalidated), [
    { line: 6, level: 'default' },
    { line: 7, level: 'default' },
  ]);
});

test('unchecked-json-cast treats casts to any-valued records and arrays as claiming nothing', () => {
  const source = `
    export function record(text: string) { return JSON.parse(text) as Record<string, any>; }
    export function list(text: string) { return JSON.parse(text) as any[]; }
  `;
  assert.deepEqual(casts(source), []);
  assert.deepEqual(
    casts('export function typed(text: string) { return JSON.parse(text) as Record<string, number>; }'),
    [{ line: 1, level: 'contextual' }],
  );
});

test('unchecked-json-cast accepts a narrowing guard that returns or throws before the cast', () => {
  const source = `
    export function early(req: { body: unknown }) {
      if (
        typeof req.body !== 'object' ||
        req.body === null ||
        !('id' in req.body) ||
        typeof req.body.id !== 'string'
      ) return;
      return req.body as { id: string };
    }
    export function thrown(req: { body: unknown }) {
      if (typeof req.body !== 'object' || req.body === null) {
        throw new Error('bad body');
      }
      return req.body as { id: string };
    }
  `;
  assert.deepEqual(casts(source), []);
  const unguarded = `
    export function logged(req: { body: unknown }) {
      if (typeof req.body !== 'object') console.warn('not an object');
      return req.body as { id: string };
    }
    export function unrelated(req: { body: unknown }, name: unknown) {
      if (typeof name !== 'string') return;
      return req.body as { id: string };
    }
    export function later(req: { body: unknown }) {
      const order = req.body as { id: string };
      if (typeof req.body !== 'object') return;
      return order;
    }
  `;
  assert.deepEqual(casts(unguarded), [
    { line: 4, level: 'default' },
    { line: 8, level: 'default' },
    { line: 11, level: 'default' },
  ]);
});

test('a guard must reject the wrong type on the same access path', () => {
  const cast = (guard: string) =>
    casts(
      'export function run(req: {body:unknown,bodyExtra:unknown}) { if (' +
        guard +
        ') return; return req.body as {id:string}; }',
    );
  assert.equal(cast("typeof req.bodyExtra !== 'object'").length, 1);
  assert.equal(cast("typeof req.body === 'object'").length, 1);
  assert.equal(cast("typeof req.body !== 'object'").length, 0);
});

test('a handler registered after a validator middleware is contextual, one without it is not', () => {
  const route = (middleware: string) => `declare const router: any;
declare function asyncMiddleware(handler: unknown): unknown;
declare const requestValidator: unknown;
interface Body { jobTypes: string[] }
function handle(req: { body: unknown }) { return (req.body as Body).jobTypes; }
router.post('/jobs', ${middleware}asyncMiddleware(handle));`;
  assert.deepEqual(casts(route('')), [{ line: 5, level: 'default' }]);
  assert.deepEqual(casts(route('requestValidator, ')), [{ line: 5, level: 'contextual' }]);
  const inlineArray = `declare function body(name: string): { isInt(): unknown };
interface Body { id: number }
export const update = [body('id').isInt(), (req: { body: unknown }) => (req.body as Body).id];`;
  assert.deepEqual(casts(inlineArray), [{ line: 3, level: 'contextual' }]);
  assert.deepEqual(casts(inlineArray.replace("body('id').isInt(), ", '')), [{ line: 3, level: 'default' }]);
});

test('only a validator word in the middleware name, on every route of a shared handler, makes it contextual', () => {
  const route = (registrations: string) => `declare const router: any;
declare const invalidateCache: unknown;
declare const validateBody: unknown;
interface Body { jobTypes: string[] }
function handle(req: { body: unknown }) { return (req.body as Body).jobTypes; }
${registrations}`;
  assert.deepEqual(casts(route("router.post('/a', invalidateCache, handle);")), [{ line: 5, level: 'default' }]);
  assert.deepEqual(casts(route("router.post('/a', validateBody, handle);")), [{ line: 5, level: 'contextual' }]);
  assert.deepEqual(casts(route("router.post('/a', validateBody, handle);\nrouter.post('/b', handle);")), [
    { line: 5, level: 'default' },
  ]);
  const shadowed = route(
    "router.post('/a', handle);\nfunction mount(handle: unknown) { router.post('/b', validateBody, handle); }",
  );
  assert.deepEqual(casts(shadowed), [{ line: 5, level: 'default' }]);
});
