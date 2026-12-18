// unguarded-boundary-access: nested reads below untyped outside values, and nullable lookups in files the compiler
// does not check for null.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import test from 'node:test';
import type { TestContext } from 'node:test';
import type { Node } from 'typescript';
import { ts } from '../../lib/shared/analysis/compiler.js';
import { analyzeProgram, reliabilityAnalyzer } from '../../lib/performance/projects.js';
import { checkBoundaryAccess } from '../../lib/reliability/boundary-access.js';
import fixBuilders from '../../lib/reliability/site-fixes/boundary-access.js';
import type { Finding } from '../../lib/shared/types.js';
import { assertLinearTime } from '../shared/linear-time.js';
import { showReviewFirst, showUnprovenRulesInChildren } from '../shared/show-review-first.js';

showUnprovenRulesInChildren();

const bin = path.resolve(import.meta.dirname, '../../bin/loadwise.js');
const ruleId = 'unguarded-boundary-access';
const prelude = [
  'interface Req { body: any; query: any }',
  'declare const users: { id: number; name: string }[];',
  'declare const registry: Map<string, { label: string }>;',
  'declare const document: Document;',
  'declare function validate(value: unknown): void;',
  'declare function respond(status: number): void;',
  '',
].join('\n');

function scratch(context: TestContext): string {
  const directory = fs.mkdtempSync(path.join(os.tmpdir(), 'loadwise-boundary-'));
  context.after(() => fs.rmSync(directory, { recursive: true, force: true }));
  return directory;
}

function analyze(
  context: TestContext,
  body: string,
  strict: boolean,
  extension = 'ts',
  reportedFile = 'src/handler.ts',
  // The analysed file's own path: the tooling reason reads where the file really lives.
  sourcePath = `src.${extension}`,
) {
  const directory = scratch(context);
  const file = path.join(directory, sourcePath);
  const text = prelude + body;
  // A file in a project folder is classified by its path inside the project, which a package.json marks.
  if (path.dirname(sourcePath) !== '.') {
    fs.mkdirSync(path.dirname(file), { recursive: true });
    fs.writeFileSync(path.join(directory, 'package.json'), '{}');
  }
  fs.writeFileSync(file, text);
  const program = ts.createProgram([file], {
    strict,
    allowJs: true,
    noEmit: true,
    target: ts.ScriptTarget.ES2022,
    lib: ['lib.es2022.d.ts', 'lib.dom.d.ts'],
    types: [],
  });
  const sourceFile = program.getSourceFile(file);
  assert.ok(sourceFile);
  const checker = program.getTypeChecker();
  const findings = checkBoundaryAccess(sourceFile, reportedFile, checker);
  return { findings, sourceFile, text, checker };
}

function lineCount(findings: Finding[]): number[] {
  return findings.map((finding) => finding.line ?? 0);
}

function fixed(context: TestContext, body: string, strict = false) {
  const { findings, sourceFile, text } = analyze(context, body, strict);
  assert.equal(findings.length, 1, JSON.stringify(findings));
  const [finding] = findings;
  const offset = sourceFile.getPositionOfLineAndCharacter((finding.line ?? 1) - 1, (finding.column ?? 1) - 1);
  let node: Node | undefined;
  (function visit(candidate: Node): void {
    if (candidate.getStart(sourceFile) <= offset && offset < candidate.end) {
      node = candidate;
      ts.forEachChild(candidate, visit);
    }
  })(sourceFile);
  const result = fixBuilders[ruleId]({ finding, node, sourceFile, text, load: () => null });
  if (!result?.edits) return { result, output: undefined };
  const output = [...result.edits]
    .sort((left, right) => right.start - left.start)
    .reduce((current, edit) => current.slice(0, edit.start) + edit.text + current.slice(edit.end), text);
  return { result, output: output.slice(prelude.length) };
}

test('flags the first nested read below request input, parsed JSON and axios data', (context) => {
  const body = [
    'export function a(req: Req) { return req.body.user.email; }',
    'export function b(raw: string) { return JSON.parse(raw).items.length; }',
    "declare const axios: { get(url: string): Promise<{ data: any }> }; // 'axios' is not installed here",
    "export async function c() { const response = await axios.get('/x'); return response.data.page.total; }",
    'export async function d(res: Response) { const payload = await res.json(); return payload.user.id; }',
    'export function e(req: Req) { const body = req.body; return body.filter.status; }',
    'export function f(ctx: { request: Req }) { return ctx.request.body.tags[0]; }',
  ].join('\n');
  const { findings } = analyze(context, body, true);
  assert.deepEqual(lineCount(findings), [7, 8, 10, 11, 12, 13]);
  assert.ok(findings.every((finding) => finding.ruleId === ruleId));
});

test('accepts a read after the same root was schema-validated in the function', (context) => {
  const body = [
    'declare const schema: { validate(value: unknown): { error?: Error } };',
    'export function a(req: Req) {',
    '  const { error } = schema.validate(req.body);',
    '  if (error) return respond(400);',
    '  return req.body.user.email;',
    '}',
    'export function b(req: Req) {',
    '  const { error } = schema.validate(req.query);',
    '  if (error) return respond(400);',
    '  return req.body.user.email;',
    '}',
  ].join('\n');
  assert.deepEqual(lineCount(analyze(context, body, true).findings), [16]);
});

function assertBoundaryLines(context: TestContext, source: string, expected: number[]): void {
  const { findings } = analyze(context, source.trim(), true);
  assert.deepEqual(lineCount(findings), expected);
}

test('requires an earlier unconditional check in the same function before trusting a boundary', (context) => {
  assertBoundaryLines(
    context,
    `
declare const schema: { validate(input: unknown): { error?: Error }; parse(input: unknown): unknown };
export function late(req: Req) { const email = req.body.user.email; schema.parse(req.body); return email; }
export function ignored(req: Req) { schema.validate(req.body); return req.body.user.email; }
export function nested(req: Req) { function check() { schema.parse(req.body); } return req.body.user.email; }
export function branch(req: Req, run: boolean) { if (run) { schema.parse(req.body); } return req.body.user.email; }
export function parsed(req: Req) { schema.parse(req.body); return req.body.user.email; }
export function rejected(req: Req) { const { error: failure } = schema.validate(req.body); if (failure) throw failure; return req.body.user.email; }
`,
    [8, 9, 10, 11],
  );
});

test('validation follows the same binding and ends when the checked value is replaced', (context) => {
  assertBoundaryLines(
    context,
    `
declare const schema: { parse(value: unknown): unknown; validate(value: unknown): { error?: Error } };
function replace(req: Req) { schema.parse(req.body); req.body = req.query; return req.body.user.email; }
function rebind(req: Req, other: Req) { schema.parse(req.body); req = other; return req.body.user.email; }
function shadow(req: Req, other: Req) { schema.parse(req.body); { const req = other; return req.body.user.email; } }
function remove(req: Req) { schema.parse(req.body); delete req["body"]; return req.body.user.email; }
function branch(req: Req, change: boolean) { schema.parse(req.body); if (change) req.body = req.query; return req.body.user.email; }
function delayed(req: Req) { const {error} = schema.validate(req.body); req.body=req.query; if(error) return; return req.body.user.email; }
function again(req: Req) { schema.parse(req.body); req.body = req.query; schema.parse(req.body); return req.body.user.email; }
function sibling(req: Req) { schema.parse(req.body); req.query = {}; return req.body.user.email; }
function date(req: Req) { Date.parse(req.body); return req.body.user.email; }
function inner(req: Req) { schema.parse(req.body); function reset() {req.body = {};} return req.body.user.email; }
function local(req: Req, other: Req) { schema.parse(req.body); { const req = other; req.body = {}; } return req.body.user.email; }
`,
    [8, 9, 10, 11, 12, 13, 16],
  );
});

test('a validated receiver must survive until the read and a local parser cannot vouch for it by name', (context) => {
  assertBoundaryLines(
    context,
    `
declare const schema: {parse(value: unknown): unknown; validate(value: unknown): {error?: Error}};
function replace(req: Req) { schema.parse(req.body); req.body.user = undefined; return req.body.user.email; }
function remove(req: Req) { schema.parse(req.body); delete req.body["user"]; return req.body.user.email; }
function identity(req: Req) { const schema = {parse(value: unknown) {return value;}}; schema.parse(req.body); return req.body.user.email; }
function arrow(req: Req) { const schema = {parse: (value: unknown) => value}; schema.parse(req.body); return req.body.user.email; }
function unknown(req: Req) { const schema: any = {parse: (value: unknown) => value}; schema.parse(req.body); return req.body.user.email; }
function partial(req: Req, stop: boolean) { const {error} = schema.validate(req.body); if (error) { if (stop) return; } return req.body.user.email; }
function later(req: Req) { schema.parse(req.body); const email = req.body.user.email; req.body = {}; return email; }
function sibling(req: Req) { schema.parse(req.body); req.body.other = undefined; return req.body.user.email; }
function validated(req: Req) { req.body.user = req.query; schema.parse(req.body); return req.body.user.email; }
`,
    [8, 9, 10, 11, 12, 13],
  );
});

test('writes through direct aliases and immediately invoked functions invalidate the original receiver', (context) => {
  assertBoundaryLines(
    context,
    `
declare const schema: {parse(value: unknown): unknown};
function aliased(req: Req) { schema.parse(req.body); const body = req.body; body.user = undefined; return req.body.user.email; }
function invoked(req: Req) { schema.parse(req.body); (() => { req.body = {}; })(); return req.body.user.email; }
async function awaited(req: Req) { schema.parse(req.body); await (async () => { req.body = {}; })(); return req.body.user.email; }
function stale(req: Req) { const body = req.body; req.body = {}; schema.parse(req.body); body.user = undefined; return req.body.user.email; }
function sibling(req: Req) { schema.parse(req.body); const body = req.body; body.other = undefined; return req.body.user.email; }
function leaf(req: Req) { schema.parse(req.body); req.body.user.email = undefined; return req.body.user.email; }
function deferred(req: Req) { schema.parse(req.body); (function* () { req.body = {}; })(); return req.body.user.email; }
function shadow(req: Req, other: Req) { schema.parse(req.body); ((req: Req) => { req.body = {}; })(other); return req.body.user.email; }
`,
    [8, 9, 10],
  );
});

test('local validate methods and computed replacements cannot vouch for a boundary read', (context) => {
  assertBoundaryLines(
    context,
    `
declare const schema: {parse(value: unknown): unknown};
function fake(req: Req) { const schema = {validate(input: unknown) { return {error: null}; }}; const {error} = schema.validate(req.body); if (error) return; return req.body.user.email; }
function dynamic(req: Req, key: string) { schema.parse(req.body); req[key] = req.query; return req.body.user.email; }
function known(req: Req) { schema.parse(req.body); const key = "body"; req[key] = req.query; return req.body.user.email; }
function nested(req: Req, key: string) { schema.parse(req.body); delete req.body[key]; return req.body.user.email; }
function sibling(req: Req) { schema.parse(req.body); const key = "query"; req[key] = {}; return req.body.user.email; }
function later(req: Req, key: string) { schema.parse(req.body); const email = req.body.user.email; req[key] = {}; return email; }
function other(req: Req, second: Req, key: string) { schema.parse(req.body); second[key] = {}; return req.body.user.email; }
`,
    [8, 9, 10, 11],
  );
});

test('only completed schema checks on the original input protect its nested reads', (context) => {
  assertBoundaryLines(
    context,
    `
interface Schema { parse(value: unknown): unknown; parseAsync(value: unknown): Promise<unknown>; transform(fn: Function): Schema; }
declare const schema: Schema;
function transformed(req: Req) { const converted = schema.transform(() => ({user:{email:"hi"}})); converted.parse(req.body); return req.body.user.email; }
async function direct(req: Req) { await schema.transform(String).parseAsync(req.body); return req.body.user.email; }
async function floating(req: Req) { schema.parseAsync(req.body); return req.body.user.email; }
async function checked(req: Req) { await schema.parseAsync(req.body); return req.body.user.email; }
`,
    [9, 10, 11],
  );
});

test('Object.assign invalidates only the validated receivers it can replace', (context) => {
  assertBoundaryLines(
    context,
    `
declare const schema: {parse(value: unknown): unknown};
function mutate(req: Req) { schema.parse(req.body); Object.assign(req.body, {user:undefined}); return req.body.user.email; }
function opaque(req: Req) { schema.parse(req.body); Object.assign(req.body, req.query); return req.body.user.email; }
function sibling(req: Req) { schema.parse(req.body); Object.assign(req.body, {other:undefined}); return req.body.user.email; }
function source(req: Req) { schema.parse(req.body); Object.assign({}, req.body); return req.body.user.email; }
function shadow(req: Req, Object: any) { schema.parse(req.body); Object.assign(req.body, req.query); return req.body.user.email; }
`,
    [8, 9],
  );
});

test('indexing repeated schema checks does not rescan the whole scope per call', (context) => {
  const scans = new Map(
    [1, 1 / 4].map((scale) => {
      const checks = 'schema.parse(req.query);\n'.repeat(800 * scale);
      const body = `declare const schema: {parse(value: unknown): unknown};
      function handler(req: Req) { ${checks} return req.body.user.email; }`;
      const { sourceFile, checker, findings } = analyze(context, body, true);
      assert.equal(findings.length, 1);
      return [scale, () => checkBoundaryAccess(sourceFile, 'src/handler.ts', checker)];
    }),
  );
  assertLinearTime((scale) => scans.get(scale)?.(), 'repeated schema checks');
});

test('checks a function with many reads for validation in time linear in its size', (context) => {
  const reads = 200;
  // Grow both statements and reads so indexing the block again for each read would be quadratic.
  const handler = (count: number) =>
    [
      'declare const schema: { validate(value: unknown): { error?: Error } };',
      'declare const log: { info(value: unknown): void };',
      'export function handler(req: Req) {',
      '  schema.validate(req.query);',
      ...Array.from({ length: count }, (_unused, index) => `  log.info(req.body.user${index}.email);`),
      '}',
    ].join('\n');
  const scans = new Map(
    [1, 1 / 4].map((scale) => {
      const { sourceFile, checker } = analyze(context, handler(reads * scale), true);
      return [scale, () => checkBoundaryAccess(sourceFile, 'src/handler.ts', checker)];
    }),
  );
  assert.equal(scans.get(1)?.().length, reads);
  assertLinearTime((scale) => scans.get(scale)?.(), 'boundary access validation lookup');
});

test('quotes a read split across lines on one line', (context) => {
  const body = 'export function a(req: Req) {\n  return req.body\n    .user\n    .email;\n}';
  const [finding] = analyze(context, body, true).findings;
  assert.ok(finding);
  assert.match(finding.message, /^`req\.body\.user\.email` reads two levels into request input/);
  assert.doesNotMatch(finding.message, /\n/);
});

test('flags a Nest body parameter typed any', (context) => {
  const body = [
    'declare function Body(): ParameterDecorator;',
    'export class Controller {',
    '  create(@Body() payload: any) { return payload.profile.name; }',
    '}',
  ].join('\n');
  assert.equal(analyze(context, body, true).findings.length, 1);
});

test('flags nullable lookups used directly when strictNullChecks is off', (context) => {
  const body = [
    'export function a(id: number) { return users.find((user) => user.id === id).name; }',
    "export function b() { const entry = registry.get('k'); return entry.label; }",
  ].join('\n');
  assert.deepEqual(lineCount(analyze(context, body, false).findings), [7, 8]);
});

test('leaves lookups to the compiler when strictNullChecks already reports them', (context) => {
  const body = [
    'export function a(id: number) { return users.find((user) => user.id === id).name; }',
    "export function b() { const entry = registry.get('k'); return entry.label; }",
  ].join('\n');
  assert.deepEqual(analyze(context, body, true).findings, []);
});

test('skips typed input, one-level reads and optional chaining', (context) => {
  const body = [
    'interface Dto { user: { email: string } }',
    'export function typed(req: { body: Dto }) { return req.body.user.email; }',
    'export function shallow(req: Req) { return req.body.user; }',
    'export function optional(req: Req) { return req.body.user?.email; }',
    'export function optionalAbove(req: Req) { return req.body?.user.email; }',
    'export function cast(req: Req) { const dto: Dto = req.body; return dto.user.email; }',
    'export function defaults(req: Req) { const { user = { email: "" } } = req.body; return user.email; }',
    'export function fallback(req: Req) { return (req.body.user ?? { email: "" }).email; }',
    'export function bang(id: number) { return users.find((user) => user.id === id)!.name; }',
  ].join('\n');
  assert.deepEqual(analyze(context, body, false).findings, []);
});

test('skips reads guarded by conditions, early returns and try/catch', (context) => {
  const body = [
    'export function a(req: Req) { if (req.body.user) return req.body.user.email; }',
    'export function b(req: Req) { return req.body.user && req.body.user.email; }',
    'export function c(req: Req) { return req.body.user ? req.body.user.email : ""; }',
    'export function d(req: Req) { if (!req.body.user) { respond(400); return; } return req.body.user.email; }',
    'export function e(req: Req) { try { return req.body.user.email; } catch { return ""; } }',
    'export function f(raw: string) { try { return JSON.parse(raw).items.length; } catch { return 0; } }',
    'export function g(req: Req) { const user = req.body.user; if (!user) throw new Error("x"); return user.email; }',
    'export function h(id: number) { const user = users.find((u) => u.id === id); if (!user) return; return user.name; }',
    'export function i(id: number) { const user = users.find((u) => u.id === id); return user && user.name; }',
  ].join('\n');
  assert.deepEqual(analyze(context, body, false).findings, []);
});

test('skips lookup calls guarded by has, some, includes or the same call', (context) => {
  const body = [
    'export function a(key: string) { if (registry.has(key)) { return registry.get(key).label; } }',
    'export function b(key: string) { return registry.has(key) ? registry.get(key).label : ""; }',
    'export function c(key: string) { if (!registry.has(key)) return; return registry.get(key).label; }',
    'export function d(id: number) { if (users.some((u) => u.id === id)) return users.find((u) => u.id === id).name; }',
    'export function e(key: string) { if (registry.get(key)) return registry.get(key).label; }',
    'export function f(key: string) { return registry.has(key) && registry.get(key).label; }',
  ].join('\n');
  assert.deepEqual(analyze(context, body, false).findings, []);
});

test('a has check on another key does not guard the lookup', (context) => {
  const body =
    'export function a(key: string, other: string) { if (registry.has(other)) { return registry.get(key).label; } }';
  assert.equal(analyze(context, body, false).findings.length, 1);
});

test('a length check does not prove an element of untyped data is present', (context) => {
  const body =
    'export function a(raw: string) { const list = JSON.parse(raw); if (list.length > 0) return list[0].status; }';
  assert.deepEqual(lineCount(analyze(context, body, true).findings), [7]);
});

test('a guard on the value a const alias was read from covers the alias', (context) => {
  const quiet = [
    'export function a(req: Req) { if (req.body && req.body.user) { const user = req.body.user; return user.email; } }',
    'export function b(req: Req) { if (!req.body.user) return; const user = req.body.user; return user.email; }',
  ].join('\n');
  assert.deepEqual(analyze(context, quiet, true).findings, []);
  const reported = [
    'export function a(req: Req) { const user = req.body.user; if (req.body.user) respond(200); return user.email; }',
    'export function b(req: Req) { if (req.body.other) { const user = req.body.user; return user.email; } }',
  ].join('\n');
  assert.deepEqual(lineCount(analyze(context, reported, true).findings), [7, 8]);
});

test('requires a present value on the path that reaches the read', (context) => {
  const statements = [
    'if (req.body.user) return; return req.body.user.email;',
    'if (!req.body.user) { [1].forEach(() => { return; }); } return req.body.user.email;',
    'if (!req.body.user) { if (flag) return; } return req.body.user.email;',
    'if (!req.body.user) return req.body.user.email;',
    'return req.body.user ?? req.body.user.email;',
    'if (!req.body.user && flag) return; return req.body.user.email;',
    'if (req.body.user === null) return; return req.body.user.email;',
    'if (!req.body.user) { try { throw Error(); } catch {} } return req.body.user.email;',
    'if (req.body.user == null) return; return req.body.user.email;',
    'if (req.body.user === null || req.body.user === undefined) return; return req.body.user.email;',
    'if (!req.body.user) { try { return; } finally {} } return req.body.user.email;',
    'req.body.user || (req.body.user = { email: "" }); return req.body.user.email;',
    '(registry.get("key")) || registry.set("key", { label: "" }); return registry.get("key").label;',
    'if (req.body.user != null) {} else return; return req.body.user.email;',
    'if (!req.body.user) { if (flag) return; else throw Error(); } return req.body.user.email;',
    'if (!req.body.user || flag) return; return req.body.user.email;',
  ];
  const cases = statements.map((body, index) => `export function case${index}(req: Req, flag:boolean) { ${body} }`);
  const { findings } = analyze(context, cases.join('\n'), false);
  assert.deepEqual(
    findings.map((finding) => [finding.ruleId, finding.line]),
    cases.slice(0, 8).map((_, index) => [ruleId, prelude.split('\n').length + index]),
  );
});

test('skips values checked by a preceding assert, invariant or assert.ok', (context) => {
  const body = [
    'declare function assert(value: unknown): void;',
    'declare namespace assert { function ok(value: unknown): void }',
    'declare function invariant(value: unknown): void;',
    'export function a(id: number) { const user = users.find((u) => u.id === id); assert(user); return user.name; }',
    'export function b(id: number) { const user = users.find((u) => u.id === id); invariant(user, "x"); return user.name; }',
    'export function c(id: number) { const user = users.find((u) => u.id === id); assert.ok(user); return user.name; }',
    'export function d(key: string) { assert(registry.has(key)); return registry.get(key).label; }',
  ].join('\n');
  assert.deepEqual(analyze(context, body, false).findings, []);
});

test('reports one finding per missing value and function', (context) => {
  const body = 'export function a(req: Req) { return [req.body.user.email, req.body.user.name]; }';
  assert.equal(analyze(context, body, true).findings.length, 1);
});

test('skips test files', (context) => {
  const directory = scratch(context);
  const file = path.join(directory, 'src.ts');
  fs.writeFileSync(file, `${prelude}export function a(req: Req) { return req.body.user.email; }`);
  const program = ts.createProgram([file], { noEmit: true, types: [], lib: ['lib.es2022.d.ts', 'lib.dom.d.ts'] });
  const sourceFile = program.getSourceFile(file);
  assert.ok(sourceFile);
  assert.deepEqual(checkBoundaryAccess(sourceFile, 'src/handler.test.ts', program.getTypeChecker()), []);
});

test('the fix reads from the first missing level with optional chaining and asks for review', (context) => {
  const { result, output } = fixed(context, 'export function a(req: Req) { return req.body.user.email.trim(); }', true);
  assert.equal(output, 'export function a(req: Req) { return req.body.user?.email.trim(); }');
  assert.equal(result?.requiresReview, true);
  assert.match(result?.note ?? '', /undefined/);
});

test('the fix locates access tokens outside of comments', (context) => {
  const body =
    'export function read(req: Req) { return [req.body.user. /* email.id */ email, req.body.user[ /* [ */ key]]; }';
  assert.equal(fixed(context, body, true).output, body.replace('user.', 'user?.').replace('user[', 'user?.['));
});

test('the fix handles brackets and lookups', (context) => {
  assert.equal(
    fixed(context, 'export function a(req: Req) { return req.body.tags[0]; }', true).output,
    'export function a(req: Req) { return req.body.tags?.[0]; }',
  );
  assert.equal(
    fixed(context, 'export function a(id: number) { const user = users.find((u) => u.id === id); return user.name; }')
      .output,
    'export function a(id: number) { const user = users.find((u) => u.id === id); return user?.name; }',
  );
});

test('no fix is offered for assignment, delete or increment targets', (context) => {
  for (const statement of [
    'req.body.user.email = "x";',
    'delete req.body.user.email;',
    'req.body.user.count++;',
    'req.body.user.items.total += 1;',
  ]) {
    const { result } = fixed(context, `export function a(req: Req) { ${statement} }`, true);
    assert.equal(result, undefined, statement);
  }
});

test('no fix is offered for destructuring assignment targets', (context) => {
  for (const statement of [
    '[req.body.a.b] = list;',
    '({ x: req.body.c.d } = source);',
    '({ ...req.body.e.f } = source);',
    '[...req.body.g.h] = list;',
    'for ([req.body.i.j] of rows) {}',
  ]) {
    const { result } = fixed(
      context,
      `declare const list: unknown[]; declare const source: any; declare const rows: unknown[][]; export function a(req: Req) { ${statement} }`,
      true,
    );
    assert.equal(result, undefined, statement);
  }
});

test('no fix is offered when the input supplies the key of a write', (context) => {
  for (const statement of [
    'store[req.body.params[0]] = req.body.params[1];',
    'store[req.body.params[0]] = 1;',
    'store[req.body.user.id].count += 1;',
    'delete store[req.body.params[0]];',
    'store[req.body.params[0]]++;',
  ]) {
    const { result } = fixed(
      context,
      `declare const store: Record<string, any>; export function a(req: Req) { ${statement} }`,
      true,
    );
    assert.equal(result, undefined, statement);
  }
});

test('no fix is offered when the JSON message supplies the key of a write', (context) => {
  const body = [
    'export class Prefs {',
    '  private _prefs: Record<string, unknown> = {};',
    '  handle(message: string) {',
    '    const parsed = JSON.parse(message);',
    '    this._prefs[parsed.params[0]] = parsed.params[1];',
    '  }',
    '}',
  ].join('\n');
  assert.equal(fixed(context, body, true).result, undefined);
});

test('the grouped fix declines an unparenthesized constructor chain', (context) => {
  const body = 'export function a(req: Req) { return [req.body.user.email, new req.body.user.Ctor()]; }';
  assert.equal(fixed(context, body, true).result, undefined);
});

test('the grouped fix preserves valid parenthesized constructors and constructor arguments', (context) => {
  const body =
    'export function a(req: Req) { return [req.body.user.email, new (req.body.user.Ctor)(req.body.user.email)]; }';
  assert.equal(
    fixed(context, body, true).output,
    'export function a(req: Req) { return [req.body.user?.email, new (req.body.user?.Ctor)(req.body.user?.email)]; }',
  );
});

test('the fix guards every read of the same value in the statement, and a rescan finds nothing to fix', (context) => {
  const body =
    'declare function use(a: unknown, b: unknown): void; export function a(req: Req) { use(req.body.params[0], req.body.params[1]); }';
  const { output } = fixed(context, body, true);
  assert.equal(
    output,
    'declare function use(a: unknown, b: unknown): void; export function a(req: Req) { use(req.body.params?.[0], req.body.params?.[1]); }',
  );
  assert.ok(output);
  assert.deepEqual(analyze(context, output, true).findings, []);
});

test('the fix leaves reads of other values and nested statements alone', (context) => {
  const { output } = fixed(
    context,
    'export function a(req: Req) { if (req.body.user.email && req.body.other) { return req.body.user.name; } }',
    true,
  );
  assert.equal(
    output,
    'export function a(req: Req) { if (req.body.user?.email && req.body.other) { return req.body.user.name; } }',
  );
});

test('the fix leaves reads from shadowed callback parameters alone', (context) => {
  assert.equal(
    fixed(
      context,
      'export function a(req: Req) { return [req.body.user.email, (req: { body: { user: { email: string } } }) => req.body.user.email]; }',
      true,
    ).output,
    'export function a(req: Req) { return [req.body.user?.email, (req: { body: { user: { email: string } } }) => req.body.user.email]; }',
  );
});

test('the fix handles a boundary read inside a concise arrow callback', (context) => {
  assert.equal(
    fixed(context, 'export function a(req: Req) { return () => req.body.user.email; }', true).output,
    'export function a(req: Req) { return () => req.body.user?.email; }',
  );
});

test('the fix preserves whitespace in bracket keys when matching receivers', (context) => {
  assert.equal(
    fixed(context, 'export function a(req: Req) { return [req.body["a b"].email, req.body["ab"].email]; }', true)
      .output,
    'export function a(req: Req) { return [req.body["a b"]?.email, req.body["ab"].email]; }',
  );
});

test('a read inside an array or object literal that is not assigned still gets the fix', (context) => {
  assert.equal(
    fixed(context, 'export function a(req: Req) { return [req.body.user.email]; }', true).output,
    'export function a(req: Req) { return [req.body.user?.email]; }',
  );
});

test('skips lookups guarded by get-or-create, fallback assignment and in-checks', (context) => {
  const body = [
    'export function a(key: string) { if (!registry.has(key)) registry.set(key, { label: "" }); return registry.get(key).label; }',
    'export function b(key: string) { if (!registry.get(key)) { registry.set(key, { label: "" }); } return registry.get(key).label; }',
    'export function c(key: string) { registry.get(key) || registry.set(key, { label: "" }); return registry.get(key).label; }',
    'export function d(req: Req) { req.body.user ??= {}; return req.body.user.email; }',
    'export function e(req: Req) { if (!req.body.user) req.body.user = {}; return req.body.user.email; }',
    "export function f(req: Req) { if (!('user' in req.body)) return; return req.body.user.email; }",
    "export function g(req: Req) { if ('user' in req.body) { return req.body.user.email; } }",
    "import _ from 'lodash';",
    "import { hasIn } from 'lodash';",
    "import has from 'lodash/has';",
    "import hasJs from 'lodash-es/has.js';",
    "export function h(req: Req) { if (_.has(req.body, 'user')) { return req.body.user.email; } }",
    "export function i(req: Req) { if (!Object.hasOwn(req.body, 'user')) return; return req.body.user.email; }",
    "export function j(req: Req) { if (hasIn(req.body, 'user')) { return req.body.user.email; } }",
    "export function k(req: Req) { if (Reflect.has(req.body, 'user')) { return req.body.user.email; } }",
    "export function l(req: Req) { if (has(req.body, 'user')) { return req.body.user.email; } }",
    "export function o(req: Req) { if (hasJs(req.body, 'user')) { return req.body.user.email; } }",
    "import { has as lodashHas } from 'lodash';",
    'const aliasHop = lodashHas;',
    'const aliasedHas = aliasHop;',
    "export function p(req: Req) { if (aliasedHas(req.body, 'user')) { return req.body.user.email; } }",
    'declare function require(id: string): any;',
    "export function m(req: Req) { const requiredHas = require('lodash').has; if (requiredHas(req.body, 'user')) { return req.body.user.email; } }",
    "export function n(req: Req) { const requiredHasIn = require('lodash-es').hasIn; if (requiredHasIn(req.body, 'user')) { return req.body.user.email; } }",
    "export function q(req: Req) { if ((Object).hasOwn(req.body, 'user')) { return req.body.user.email; } }",
  ].join('\n');
  assert.deepEqual(analyze(context, body, false).findings, []);
});

test('get-or-create on another key or a plain non-exiting check still reports', (context) => {
  const body = [
    'export function a(key: string, other: string) { if (!registry.has(key)) registry.set(other, { label: "" }); return registry.get(key).label; }',
    'export function b(key: string) { if (!registry.has(key)) { respond(404); } return registry.get(key).label; }',
    "export function c(req: Req) { if (!('other' in req.body)) return; return req.body.user.email; }",
    "import _ from 'lodash';",
    "export function d(req: Req) { if (_.has(req.body, 'other')) { return req.body.user.email; } }",
    'declare const checks: { has(value: unknown, key: string): boolean };',
    "export function e(req: Req) { if (checks.has(req.body, 'user')) { return req.body.user.email; } }",
    "export function f(req: Req, has: (value: unknown, key: string) => boolean) { if (has(req.body, 'user')) { return req.body.user.email; } }",
    "import notLodash from 'lodash-es/map.js';",
    "export function i(req: Req) { if (notLodash(req.body, 'user')) { return req.body.user.email; } }",
    'declare function require(id: string): any;',
    "export function g(req: Req) { const customHas = require('./checks').has; if (customHas(req.body, 'user')) { return req.body.user.email; } }",
    "export function h(req: Req) { const otherHas = require('lodash').map; if (otherHas(req.body, 'user')) { return req.body.user.email; } }",
    'function localHas(value: unknown, key: string): boolean { return key in Object(value); }',
    'const aliasedLocalHas = localHas;',
    "export function j(req: Req) { if (aliasedLocalHas(req.body, 'user')) { return req.body.user.email; } }",
    "export function k(req: Req) { const Object = { hasOwn: () => true }; if ((Object).hasOwn(req.body, 'user')) { return req.body.user.email; } }",
  ].join('\n');
  assert.equal(analyze(context, body, false).findings.length, 11);
});

test('rel --json reports the finding through the CLI', (context) => {
  const directory = scratch(context);
  fs.writeFileSync(
    path.join(directory, 'tsconfig.json'),
    JSON.stringify({ compilerOptions: { target: 'ES2022', module: 'NodeNext', types: [] }, include: ['*.ts'] }),
  );
  fs.writeFileSync(
    path.join(directory, 'handler.ts'),
    'export function handle(req, res) {\n  res.send(req.body.user.email);\n}\n',
  );
  const run = spawnSync(process.execPath, [bin, ...showReviewFirst(['rel', '--json'])], {
    cwd: directory,
    encoding: 'utf8',
    timeout: 120000,
  });
  assert.equal(run.status, 1, run.stderr);
  const report: { findings: Finding[] } = JSON.parse(run.stdout);
  const matches = report.findings.filter((finding) => finding.ruleId === ruleId);
  assert.equal(matches.length, 1);
  assert.equal(matches[0].line, 2);
});

test('reports unchecked findLast and ReadonlyMap results only without strict null checks', (context) => {
  const body = [
    'declare global { interface Array<T> { findLast(predicate: (item: T) => boolean): T | undefined; } }',
    'declare const records: ReadonlyMap<string, { name: string }>;',
    'export function latest() { return users.findLast(user => user.id === 1).name; }',
    'export function label() { return records.get("key").name; }',
    'export function safe() { return records.get("key")?.name; }',
  ].join('\n');
  assert.deepEqual(lineCount(analyze(context, body, false).findings), [9, 10]);
  assert.deepEqual(analyze(context, body, true).findings, []);
});

test('does not report DOM lookups, which are not outside input', (context) => {
  const body = "export function c() { const node = document.getElementById('x'); return node.textContent; }";
  assert.deepEqual(analyze(context, body, false).findings, []);
});

test('does not report reads below an import that did not resolve', (context) => {
  const body = [
    "import axios from 'not-installed';",
    "import { handler } from 'also-missing';",
    "export async function a() { const response = await axios.get('/x'); return response.data.page.total; }",
    'export function b() { return handler.body.user.email; }',
  ].join('\n');
  assert.deepEqual(analyze(context, body, true).findings, []);
});

test('skips reads guarded inside the same expression', (context) => {
  const body = [
    'export function a(req: Req) { return req.body.user?.email ?? ""; }',
    'export function b(req: Req) { return req.body.user ? req.body.user.email : ""; }',
    'export function c(req: Req) { return !req.body.user || req.body.user.email; }',
  ].join('\n');
  assert.deepEqual(analyze(context, body, false).findings, []);
});

const committedManifest = '{"scripts":{"build":"build-fixture","test":"test-fixture"}}\n';

function manifestFixture(context: TestContext, source: string, extension = 'mts') {
  const directory = scratch(context);
  const manifest = path.join(directory, 'package.json');
  const file = path.join(directory, `tool.${extension}`);
  fs.writeFileSync(manifest, committedManifest);
  fs.writeFileSync(file, source);
  const program = ts.createProgram([file], { noEmit: true, types: [], module: ts.ModuleKind.NodeNext });
  const sourceFile = program.getSourceFile(file);
  assert.ok(sourceFile);
  const checker = program.getTypeChecker();
  const locations = (findings: Finding[]) =>
    findings.filter((finding) => finding.ruleId === ruleId).map(({ ruleId, line }) => ({ ruleId, line }));
  return {
    manifest,
    findings: () => locations(checkBoundaryAccess(sourceFile, `source/tool.${extension}`, checker)),
    refresh: () => locations(analyzeProgram({ program, analyzers: [reliabilityAnalyzer] }).findings),
  };
}

test('distinguishes source-relative package manifest fields from unverified parsing', (context) => {
  const source = [
    "import fs from 'node:fs';",
    "import path from 'node:path';",
    "import { fileURLToPath } from 'node:url';",
    'const filename = fileURLToPath(import.meta.url);',
    'const directory = path.dirname(filename);',
    "const manifestFile = path.join(directory, 'package.json');",
    "const manifest = JSON.parse(fs.readFileSync(manifestFile, 'utf8'));",
    'export const buildScript = manifest.scripts.build;',
    'export const missingParent = manifest.absentFixtureProperty.build;',
    "const direct = JSON.parse(fs.readFileSync(new URL('./package.json', import.meta.url), 'utf8'));",
    'export const testScript = direct.scripts.test;',
    "export function uncertain(raw: string) { return JSON.parse(raw + 'package.json').value.key; }",
    "export function dynamic(file: string) { return JSON.parse(fs.readFileSync(file, 'utf8')).scripts.test; }",
    'const alias = manifest;',
    'delete alias.scripts;',
    'export const removedParent = manifest.scripts.build;',
    'const directAlias = direct;',
    'directAlias.scripts = undefined;',
    'export const replacedParent = direct.scripts.build;',
  ].join('\n');
  const fixture = manifestFixture(context, source);
  assert.deepEqual(
    fixture.findings(),
    [9, 12, 13, 16, 19].map((line) => ({ ruleId, line })),
  );
});

test('a write to another manifest field keeps the read field verified', (context) => {
  const source = [
    "import fs from 'node:fs';",
    "const manifest = JSON.parse(fs.readFileSync(new URL('./package.json', import.meta.url), 'utf8'));",
    "manifest.main = './dist/index.js';",
    "manifest.scripts.build = 'rebuild';",
    'export const command = manifest.scripts.test;',
    "const replaced = JSON.parse(fs.readFileSync(new URL('./package.json', import.meta.url), 'utf8'));",
    'replaced.scripts = {};',
    'export const replacedCommand = replaced.scripts.test;',
    "const keyed = JSON.parse(fs.readFileSync(new URL('./package.json', import.meta.url), 'utf8'));",
    'declare const field: string;',
    'keyed[field] = {};',
    'export const keyedCommand = keyed.scripts.test;',
  ].join('\n');
  assert.deepEqual(
    manifestFixture(context, source).findings(),
    [8, 12].map((line) => ({ ruleId, line })),
  );
});

test('keeps verified manifest primitives through calls and subsequent reads, but withholds proof after object escapes', (context) => {
  const source = [
    "import fs from 'node:fs';",
    'declare function consume(value: unknown): void;',
    "const manifest = JSON.parse(fs.readFileSync(new URL('./package.json', import.meta.url), 'utf8'));",
    'consume(manifest.scripts.build);',
    'export const scriptLength = manifest.scripts.test.length;',
    'consume(manifest.scripts);',
    'export const afterCall = manifest.scripts.test;',
    "const other = JSON.parse(fs.readFileSync(new URL('./package.json', import.meta.url), 'utf8'));",
    'const wrapped = { other };',
    'export const afterAlias = other.scripts.test;',
    "const shared = JSON.parse(fs.readFileSync(new URL('./package.json', import.meta.url), 'utf8'));",
    'export { shared };',
    'export function afterExport() { return shared.scripts.test; }',
  ].join('\n');
  const fixture = manifestFixture(context, source);
  assert.deepEqual(
    fixture.findings(),
    [7, 10, 13].map((line) => ({ ruleId, line })),
  );
});

test('rechecks the manifest file when the same program is scanned again, without consulting Git', (context) => {
  const source = [
    "import fs from 'node:fs';",
    "const manifest = JSON.parse(fs.readFileSync(new URL('./package.json', import.meta.url), 'utf8'));",
    'export const command = manifest.scripts.build;',
  ].join('\n');
  const fixture = manifestFixture(context, source);
  assert.deepEqual(fixture.refresh(), []);
  fs.writeFileSync(fixture.manifest, '{"scripts":{"build":"modified"}}\n');
  assert.deepEqual(fixture.refresh(), []);
  fs.writeFileSync(fixture.manifest, '{"name":"fixture"}\n');
  assert.deepEqual(fixture.refresh(), [{ ruleId, line: 3 }]);
  // Without the file there is no evidence against the project's own manifest, as in v0.8.0.
  fs.rmSync(fixture.manifest);
  assert.deepEqual(fixture.refresh(), []);
  fs.writeFileSync(fixture.manifest, committedManifest);
  assert.deepEqual(fixture.refresh(), []);
});

test('verifies a CommonJS __dirname-relative manifest read like an import.meta.url one', (context) => {
  const source = [
    "const fs = require('fs');",
    "const path = require('path');",
    "const pkg = JSON.parse(fs.readFileSync(path.join(__dirname, 'package.json'), 'utf8'));",
    'module.exports = pkg.scripts.build;',
    'module.exports.missing = pkg.engines.node;',
    "const viaFilename = JSON.parse(fs.readFileSync(path.resolve(path.dirname(__filename), 'package.json'), 'utf8'));",
    'module.exports.test = viaFilename.scripts.test;',
  ].join('\n');
  assert.deepEqual(manifestFixture(context, source, 'cts').findings(), [{ ruleId, line: 5 }]);
});

test('keeps trusting own manifest reads whose file cannot be resolved or compared', (context) => {
  const source = [
    "import fs from 'node:fs';",
    "import { readFile } from 'node:fs/promises';",
    "import path from 'node:path';",
    'declare const process: { cwd(): string };',
    "export const cwdRelative = JSON.parse(fs.readFileSync('package.json', 'utf8')).engines.node;",
    "export const cwdJoined = JSON.parse(fs.readFileSync(path.join(process.cwd(), 'package.json'), 'utf8')).engines.node;",
    "export const noFile = JSON.parse(fs.readFileSync(new URL('./absent/package.json', import.meta.url), 'utf8')).engines.node;",
    "export const asyncRead = JSON.parse(await readFile(new URL('./package.json', import.meta.url), 'utf8')).scripts.build;",
    "export const asyncMissing = JSON.parse(await fs.promises.readFile(new URL('./package.json', import.meta.url), 'utf8')).engines.node;",
  ].join('\n');
  assert.deepEqual(manifestFixture(context, source).findings(), [{ ruleId, line: 9 }]);
});

test('verifies a manifest read held in a const before parsing like an inline read', (context) => {
  const source = [
    "import fs from 'node:fs';",
    "const raw = fs.readFileSync(new URL('./package.json', import.meta.url), 'utf8');",
    'const manifest = JSON.parse(raw);',
    'export const found = manifest.scripts.build;',
    'export const missing = manifest.engines.node;',
    "const absentRaw = fs.readFileSync(new URL('./absent/package.json', import.meta.url), 'utf8');",
    'export const noFile = JSON.parse(absentRaw).engines.node;',
  ].join('\n');
  assert.deepEqual(manifestFixture(context, source).findings(), [{ ruleId, line: 5 }]);
});

test('verifies manifest reads through aliased Node readers', (context) => {
  const source = [
    "import { readFileSync as read } from 'node:fs';",
    "import { readFile as load } from 'node:fs/promises';",
    "const manifest = JSON.parse(read(new URL('./package.json', import.meta.url), 'utf8'));",
    'export const found = manifest.scripts.build;',
    'export const missing = manifest.engines.node;',
    "const loaded = JSON.parse(await load(new URL('./package.json', import.meta.url), 'utf8'));",
    'export const asyncFound = loaded.scripts.test;',
    'export const asyncMissing = loaded.engines.node;',
  ].join('\n');
  assert.deepEqual(
    manifestFixture(context, source).findings(),
    [5, 8].map((line) => ({ ruleId, line })),
  );
});

test('withholds manifest proof after a conditional alias can escape', (context) => {
  const source = [
    "import fs from 'node:fs';",
    'declare function consume(value: unknown): void;',
    'declare const enabled: boolean;',
    "const manifest = JSON.parse(fs.readFileSync(new URL('./package.json', import.meta.url), 'utf8'));",
    'const candidate = enabled ? manifest : undefined;',
    'consume(candidate);',
    'export const command = manifest.scripts.build;',
  ].join('\n');
  const fixture = manifestFixture(context, source);
  assert.deepEqual(fixture.findings(), [{ ruleId, line: 7 }]);
});

test('a logical-and can pass an object only through its right operand', (context) => {
  const source = [
    "import fs from 'node:fs';",
    'declare function consume(value: unknown): void;',
    'declare const enabled: boolean;',
    "const manifest = JSON.parse(fs.readFileSync(new URL('./package.json', import.meta.url), 'utf8'));",
    'consume(manifest.scripts && manifest.scripts.build);',
    'export const afterPrimitive = manifest.scripts.test;',
    'consume(enabled && manifest.scripts);',
    'export const afterObject = manifest.scripts.test;',
  ].join('\n');
  const fixture = manifestFixture(context, source);
  assert.deepEqual(fixture.findings(), [{ ruleId, line: 8 }]);
});

test('a previous call may change a shared manifest but cannot change a fresh parse', (context) => {
  const source = [
    "import fs from 'node:fs';",
    "const filename = new URL('./package.json', import.meta.url);",
    'const shared = JSON.parse(fs.readFileSync(filename, "utf8"));',
    'export function sharedRead() {',
    '  const command = shared.scripts.build;',
    '  delete shared.scripts;',
    '  return command;',
    '}',
    'export function freshRead() {',
    '  const local = JSON.parse(fs.readFileSync(filename, "utf8"));',
    '  const command = local.scripts.build;',
    '  delete local.scripts;',
    '  return command;',
    '}',
  ].join('\n');
  const fixture = manifestFixture(context, source);
  assert.deepEqual(fixture.findings(), [{ ruleId, line: 5 }]);
});

test('concise arrows can return mutable manifest objects without escaping primitive fields', (context) => {
  const source = [
    "import fs from 'node:fs';",
    "const filename = new URL('./package.json', import.meta.url);",
    'const primitiveOnly = JSON.parse(fs.readFileSync(filename, "utf8"));',
    'const getBuild = () => primitiveOnly.scripts.build;',
    'getBuild();',
    'export const beforeEscape = primitiveOnly.scripts.test;',
    'const manifest = JSON.parse(fs.readFileSync(filename, "utf8"));',
    'const getManifest = () => manifest;',
    'const shared = getManifest();',
    'delete shared.scripts;',
    'export const afterEscape = manifest.scripts.test;',
  ].join('\n');
  const fixture = manifestFixture(context, source);
  assert.deepEqual(fixture.findings(), [{ ruleId, line: 11 }]);
});

test('present package.json primitive/array prototype reads and non-mutating inspections stay quiet', (context) => {
  const source = [
    "import fs from 'node:fs';",
    "const filename = new URL('./package.json', import.meta.url);",
    'const pkg = JSON.parse(fs.readFileSync(filename, "utf8"));',
    'export function scriptNames(): string[] { return Object.keys(pkg.scripts); }',
    'export function startCommand(): string { return pkg.scripts.build; }',
    'export function majorVersion(): string { return pkg.version.split(".")[0]; }',
    'export function hasKeyword(word: string): boolean { return pkg.keywords.includes(word); }',
    'export const nameLen: number = pkg.name.length;',
    'export const missingEngine = pkg.engines.node;',
    'export const missingScript = pkg.scripts.nothing.trim();',
    'const escaped = JSON.parse(fs.readFileSync(filename, "utf8"));',
    'export function helperReplace(patcher: { replace(x: unknown): void }) { patcher.replace(escaped); return escaped.scripts.build; }',
    'export function mapCallback() { escaped.contributors.map((c: any) => { c.name = "x"; }); return escaped.contributors[0].name; }',
  ].join('\n');
  const fixture = manifestFixture(context, source);
  fs.writeFileSync(
    fixture.manifest,
    JSON.stringify({
      name: 'demo',
      version: '1.2.3',
      keywords: ['lint'],
      contributors: [{ name: 'alice' }],
      scripts: { build: 'tsc' },
    }),
  );
  assert.deepEqual(fixture.findings(), [
    { ruleId, line: 9 },
    { ruleId, line: 10 },
    { ruleId, line: 12 },
    { ruleId, line: 13 },
  ]);
});

test('only functions that can run before the read invalidate verified manifest proof', (context) => {
  const source = [
    "import fs from 'node:fs';",
    "const filename = new URL('./package.json', import.meta.url);",
    'const topLevel = JSON.parse(fs.readFileSync(filename, "utf8"));',
    'export const topLevelRead = topLevel.scripts.build;',
    '(() => { delete topLevel.scripts; })();',
    'export function freshRead() {',
    '  const fresh = JSON.parse(fs.readFileSync(filename, "utf8"));',
    '  const beforeIife = fresh.scripts.build;',
    '  (function () { delete fresh.scripts; })();',
    '  return beforeIife;',
    '}',
    'const shared = JSON.parse(fs.readFileSync(filename, "utf8"));',
    'export function sharedRead() {',
    '  const beforeIife = shared.scripts.build;',
    '  (() => { delete shared.scripts; })();',
    '  return beforeIife;',
    '}',
    'const hoisted = JSON.parse(fs.readFileSync(filename, "utf8"));',
    'change();',
    'export const afterHoisted = hoisted.scripts.build;',
    'function change() { (() => { delete hoisted.scripts; })(); }',
    'const repeated = JSON.parse(fs.readFileSync(filename, "utf8"));',
    'for (const step of [1, 2]) {',
    '  const duringLoop = repeated.scripts.build;',
    '  (() => { delete repeated.scripts; })();',
    '}',
    'const switched = JSON.parse(fs.readFileSync(filename, "utf8"));',
    'switch (2) {',
    '  default: { const current = switched.scripts.build; break; }',
    '  case (() => { delete switched.scripts; return 1; })(): break;',
    '}',
  ].join('\n');
  const fixture = manifestFixture(context, source);
  assert.deepEqual(
    fixture.findings(),
    [14, 20, 24, 29].map((line) => ({ ruleId, line })),
  );
});

test('destructuring targets invalidate manifest proof while destructuring reads keep it', (context) => {
  const source = [
    "import fs from 'node:fs';",
    "const filename = new URL('./package.json', import.meta.url);",
    'const objectTarget = JSON.parse(fs.readFileSync(filename, "utf8"));',
    '({ replacement: objectTarget.scripts.build } = { replacement: undefined });',
    'export const afterObjectWrite = objectTarget.scripts.build.length;',
    'const arrayTarget = JSON.parse(fs.readFileSync(filename, "utf8"));',
    '([{ replacement: arrayTarget.scripts.build }] = [{ replacement: undefined }]);',
    'export const afterArrayWrite = arrayTarget.scripts.build.length;',
    'const original = JSON.parse(fs.readFileSync(filename, "utf8"));',
    'const [script] = [original.scripts.build];',
    'const { [original.scripts.test]: extracted } = {};',
    'export const stillVerified = original.scripts.build.length;',
  ].join('\n');
  const fixture = manifestFixture(context, source);
  assert.deepEqual(
    fixture.findings(),
    [5, 8].map((line) => ({ ruleId, line })),
  );
});

test('does not report a project reading its own package.json or a config file', (context) => {
  const manifest =
    "export function a(raw: string) { return JSON.parse(readFileSync('package.json', 'utf8')).exports.import; }";
  assert.deepEqual(
    analyze(context, `declare function readFileSync(p: string, e: string): string;\n${manifest}`, true).findings,
    [],
  );
  const configBody = 'export function b(req: Req) { return req.body.user.email; }';
  assert.deepEqual(analyze(context, configBody, true, 'ts', 'rollup.config.js').findings, []);
});

test('does not report response data read through a client typed by an unresolved import', (context) => {
  const body = [
    "import { Client } from 'not-installed';",
    'export class Provider {',
    '  private client: Client;',
    "  async send() { const response = await this.client.post('/x'); return response.data.data.uid; }",
    '}',
  ].join('\n');
  assert.deepEqual(analyze(context, body, true).findings, []);
});

test('propagates alias candidates linearly regardless of declaration order', (context) => {
  const fns = Array.from(
    { length: 400 },
    (_, index) =>
      `export function project${index}(alias${index}: { value: number }) { const alias${index + 1} = alias${index}; return alias${index + 1}.value; }`,
  );
  const entry = 'export function entry(req: Req) { const alias0 = req.body; return alias0.nested.field; }';
  const forward = [entry, ...fns].join('\n');
  const reverse = [...fns.toReversed(), entry].join('\n');
  assert.equal(analyze(context, forward, true).findings.length, 1);
  assert.equal(analyze(context, reverse, true).findings.length, 1);

  const badSource =
    'export function bad(req: Req) { const a = req.body; const b = a; const c = b; return c.nested.field; }';
  const badFindings = analyze(context, badSource, true).findings;
  assert.deepEqual(
    badFindings.map(({ ruleId, line, column }) => ({ ruleId, line, column })),
    [{ ruleId: 'unguarded-boundary-access', line: prelude.split('\n').length, column: 95 }],
  );
  const optionalSafeSource =
    'export function optionalSafe(req: Req) { const a = req.body; const b = a; return b?.nested.field; }';
  assert.deepEqual(analyze(context, optionalSafeSource, true).findings, []);

  const lookupCase = 'export function lookup(key: string) { const row = registry.get(key); return row.label; }';
  assert.equal(analyze(context, lookupCase, false).findings.length, 1);
});

test('optional chains and nested fallback initializers prove presence on the matching paths', (context) => {
  const source = [
    'export function a(req: Req) { if (req.body.user?.email) return req.body.user.email; }',
    'export function b(req: Req) { if (!req.body.user?.email) return req.body.user.email; }',
    'export function c(req: Req, flag: boolean) { if (!req.body.user) { if (flag) req.body.user = {}; else req.body.user = {}; } return req.body.user.email; }',
    'export function d(req: Req, flag: boolean) { if (!req.body.user) { if (flag) req.body.user = {}; } return req.body.user.email; }',
  ].join('\n');
  const { findings } = analyze(context, source, false);
  const first = prelude.split('\n').length;
  assert.deepEqual(lineCount(findings), [first + 1, first + 3]);
});

test('typeof and Array.isArray tests guard the read below them', (context) => {
  const guarded = [
    'export function a(req: Req) { return typeof req.body.tag !== "string" || req.body.tag.length > 4; }',
    'export function b(req: Req) { return Array.isArray(req.body?.posts) ? req.body.posts.map((post: unknown) => post) : []; }',
    'export function c(req: Req) { return typeof req.body.tag === "string" && req.body.tag.length > 4; }',
  ].join('\n');
  assert.deepEqual(lineCount(analyze(context, guarded, true).findings), []);
  const unguarded = [
    'export function a(req: Req) { return typeof req.body.tag === "undefined" || req.body.tag.length > 4; }',
    'export function b(req: Req) { return typeof req.body.tag === "object" && req.body.tag.length > 4; }',
    'export function c(req: Req) { return !Array.isArray(req.body.posts) && req.body.posts.length; }',
  ].join('\n');
  assert.equal(analyze(context, unguarded, true).findings.length, 3);
});

test('a shadowed Array.isArray does not guard the read below it', (context) => {
  const shadowed = [
    'export function a(req: Req) { const Array = { isArray: (value: unknown) => true }; return Array.isArray(req.body?.posts) ? req.body.posts.map((post: unknown) => post) : []; }',
  ].join('\n');
  assert.equal(analyze(context, shadowed, true).findings.length, 1);
});

test('a validator builder name counts only when called, and an unprotected use of the handler blocks the reason', (context) => {
  const routed = (registration: string, extra = '') =>
    [
      'declare const router: any;',
      'declare const cache: any;',
      'declare const query: unknown;',
      'declare const body: any;',
      'function add(req: Req) { return req.body.user.email; }',
      registration,
      extra,
    ].join('\n');
  const reasonOf = (source: string) => analyze(context, source, false).findings[0].contextualReason;
  assert.match(reasonOf(routed("router.post('/add', body('id').isInt(), add);")) ?? '', /validator/);
  assert.equal(reasonOf(routed("router.post('/add', cache(query), add);")), undefined);
  assert.equal(reasonOf(routed("router.post('/add', query, add);")), undefined);
  const guarded = "router.post('/add', body('id').isInt(), add);";
  assert.equal(reasonOf(routed(guarded, "router.get('/open', (req: Req) => add(req));")), undefined);
  assert.match(reasonOf(routed(guarded, 'export { add };')) ?? '', /validator/);
});

test('a read behind a validator middleware, in a script, or on a typed json<T>() body is not a plain finding', (context) => {
  const routed = (middleware: string) =>
    [
      'declare const router: any;',
      'declare const checkValidator: unknown;',
      'function add(req: Req) { return req.body.user.email; }',
      `router.post('/add', ${middleware}add);`,
    ].join('\n');
  const [plain] = analyze(context, routed(''), false).findings;
  assert.equal(plain.contextualReason, undefined);
  const [validated] = analyze(context, routed('checkValidator, '), false).findings;
  assert.match(validated.contextualReason ?? '', /validator/);
  const acronym = routed('JWTValidator, ').replace('checkValidator', 'JWTValidator');
  const [acronymValidated] = analyze(context, acronym, false).findings;
  assert.match(acronymValidated.contextualReason ?? '', /validator/);

  const script = analyze(
    context,
    'export function a(req: Req) { return req.body.user.email; }',
    false,
    'ts',
    'scripts/summary.ts',
    'scripts/summary.ts',
  );
  assert.equal(script.findings.length, 1);
  assert.match(script.findings[0].contextualReason ?? '', /script, tooling or fixture file/);
  const typed = [
    'declare const ky: { get(url: string): { json<T = any>(): Promise<T> } };',
    'interface Meta { columns: { id: string }[] }',
    "export async function a() { const meta = await ky.get('/m').json<Meta>(); return meta.columns.length; }",
    "export async function b() { const meta = await ky.get('/m').json<any>(); return meta.columns.length; }",
  ].join('\n');
  const typedFindings = analyze(context, typed, true).findings;
  assert.deepEqual(lineCount(typedFindings), [9, 10]);
  assert.match(typedFindings[0].contextualReason ?? '', /validated at runtime/);
  assert.equal(typedFindings[1].contextualReason, undefined);
});
