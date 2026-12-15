// The taint engine through its public interface: sources, propagation, sanitizers and the bounded
// call hops.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lint, withContext, sinkArgument, stubs } from './helpers.js';
import { withProgram } from '../performance/helpers.js';
import { createTaint } from '../../lib/security/taint/index.js';
import { createResolutionCache } from '../../lib/security/taint/resolution-cache.js';
import * as ts from 'typescript';
import type { Expression, Node, SourceFile } from 'typescript';
import type { ProgramAdapter, SecurityRuleContext, SinkKind, TaintResult, TaintState } from '../../lib/shared/types.js';

const sinkDeclaration = 'declare function sink(value: unknown): void;';

function traced(source: string, files: Record<string, string> = stubs.express, sinkKind: SinkKind = 'sql') {
  return withContext(source, files, (context: SecurityRuleContext, sourceFile: SourceFile) =>
    context.taint.trace(sinkArgument(sourceFile), sinkKind),
  );
}

// `trace` takes a SinkKind; Reflect.apply lets a test hand it a kind outside that union.
function tracedWithKind(source: string, sinkKind: string) {
  return withContext(source, stubs.express, (context: SecurityRuleContext, sourceFile: SourceFile) =>
    Reflect.apply(context.taint.trace, context.taint, [sinkArgument(sourceFile), sinkKind]),
  );
}

function expressRoute(body: string, preamble = '') {
  return [
    "import express from 'express';",
    sinkDeclaration,
    preamble,
    'const app = express();',
    `app.get('/items', (req, res) => { ${body} });`,
  ].join('\n');
}

test('express request fields are sources with and without the installed types', () => {
  const source = expressRoute('const sort = req.query.sort; sink("ORDER BY " + sort);');
  const typed = traced(source);
  assert.ok(typed);
  assert.equal(typed.label, 'req.query.sort');
  assert.equal(typed.sourceKind, 'request');
  assert.equal(typed.hops, 0);
  assert.equal(typed.whole, false);
  assert.ok(typed.steps.length >= 2);
  assert.deepEqual(Object.keys(typed.steps[0]), ['file', 'line', 'text']);
  assert.equal(traced(expressRoute('sink(req.body.name.trim());'), {})?.label, 'req.body.name');
});

test('server-derived request fields and handlers that are not routes are clean', () => {
  assert.equal(traced(expressRoute('sink(req.user.id);')), undefined);
  const helper = `${sinkDeclaration}\nfunction format(req: { query: { q: string } }, width: number) { sink(req.query.q); }`;
  assert.equal(traced(helper, {}), undefined);
});

test('archive names are distinct sources through destructuring and a local call', () => {
  const source = [
    "import Archive from 'adm-zip';",
    "import { join as combine } from 'node:path';",
    sinkDeclaration,
    'declare const archive: string, directory: string;',
    'function record(name: string) { sink(combine(directory, name)); }',
    'const entries = new Archive(archive).getEntries();',
    'for (const { entryName: label } of entries) record(label);',
  ].join('\n');
  const result = traced(source, {}, 'archive-path');
  assert.equal(result?.sourceKind, 'archive-entry');
  assert.equal(result?.hops, 1);
  assert.match(result.label, /entryName|label/);
  assert.equal(Boolean(traced(source, {}, 'path')), false);
});

test('nest parameter decorators are sources and a parsing pipe sanitizes', () => {
  const controller = (parameter: string) =>
    [
      "import { Controller, Get, Param, ParseIntPipe, Query } from '@nestjs/common';",
      sinkDeclaration,
      `@Controller() class Items { @Get() find(${parameter}) { sink(\`id \${value}\`); } }`,
    ].join('\n');
  assert.equal(traced(controller("@Query('q') value: string"), stubs.nest)?.label, "@Query('q') value");
  assert.equal(traced(controller("@Param('id', ParseIntPipe) value: number"), stubs.nest), undefined);
});

test('values pass through local wrappers and string methods but not through unknown calls', () => {
  assert.equal(
    traced(expressRoute('sink(wrap(req.query.q));', "const wrap = (value: string) => 'x' + value;"))?.label,
    'req.query.q',
  );
  assert.equal(
    traced(expressRoute('sink(escape(req.query.q));', 'declare function escape(v: string): string;')),
    undefined,
  );
});

test('string concat, replace and replaceAll follow built-in output arguments without tainting search patterns', () => {
  assert.equal(traced(expressRoute("sink('prefix-'.concat(req.query.q));"))?.label, 'req.query.q');
  assert.equal(traced(expressRoute("sink('prefix-'.concat('safe', req.query.q));"))?.label, 'req.query.q');
  assert.equal(traced(expressRoute("sink(['safe'].concat(req.body.items));"))?.label, 'req.body.items');
  assert.equal(traced(expressRoute("sink('template'.replace('a', req.query.q));"))?.label, 'req.query.q');
  assert.equal(traced(expressRoute("sink('template'.replaceAll('a', req.query.q));"))?.label, 'req.query.q');
  assert.equal(traced(expressRoute("sink('template'.replace(req.query.pat, 'safe'));")), undefined);
  assert.equal(traced(expressRoute("sink('template'.replaceAll(req.query.pat, 'safe'));")), undefined);
  assert.equal(traced(expressRoute("sink('template'.replace('a', 'b'));")), undefined);
  assert.equal(traced(expressRoute("sink('prefix-'.concat('safe'));")), undefined);
  assert.equal(traced(expressRoute("sink('prefix-'.concat(req.body.name));"), stubs.express, 'nosql'), undefined);
  assert.equal(
    traced(expressRoute("sink('template'.replace('a', req.body.name));"), stubs.express, 'nosql'),
    undefined,
  );
  const custom =
    "const custom = { concat: (_v: string) => 'safe', replace: (_p: string, _r: string) => 'safe', replaceAll: (_p: string, _r: string) => 'safe' };";
  assert.equal(traced(expressRoute('sink(custom.concat(req.query.q));', custom)), undefined);
  assert.equal(traced(expressRoute("sink(custom.replace('a', req.query.q));", custom)), undefined);
  assert.equal(traced(expressRoute("sink(custom.replaceAll('a', req.query.q));", custom)), undefined);
});

test('numeric conversions, allowlist guards and String() for NoSQL sanitize', () => {
  assert.equal(traced(expressRoute('sink(Number(req.query.n));')), undefined);
  const guarded = 'const s = req.query.s; if (!ALLOWED.includes(s)) return; sink(s);';
  assert.equal(traced(expressRoute(guarded, "const ALLOWED = ['name', 'date'];")), undefined);
  assert.equal(traced(expressRoute('sink(String(req.body.n));'), stubs.express, 'nosql'), undefined);
  assert.ok(traced(expressRoute('sink(req.body.n);'), stubs.express, 'nosql'));
});

test('string method aliases sanitize NoSQL values while object methods of the same name do not', () => {
  const stringMethod = expressRoute('const value = req.body.name.trim(); sink(value);');
  assert.equal(Boolean(traced(stringMethod, stubs.express, 'nosql')), false);
  assert.equal(traced(stringMethod)?.label, 'req.body.name');
  const objectMethod = expressRoute('sink((req.body as { slice(): object }).slice());');
  assert.ok(traced(objectMethod, stubs.express, 'nosql'));
});

test('regex escaping sanitizes only the escaped part and only for regex sinks', () => {
  const metacharacters = /[.*+?^${}()|[\]\\]/g;
  const preamble = `const escapePattern = (text: string) => text.replace(${metacharacters}, '\\\\$&');`;
  const source = expressRoute('const escaped = escapePattern(req.query.term); sink(escaped);', preamble);
  assert.equal(Boolean(traced(source, stubs.express, 'regex')), false);
  assert.equal(traced(source)?.label, 'req.query.term');
  const mixed = expressRoute('sink(escapePattern(req.query.term) + req.query.suffix);', preamble);
  assert.equal(traced(mixed, stubs.express, 'regex')?.label, 'req.query.suffix');
  const partial = expressRoute("sink(req.query.term.replace(/[a-z]/g, '\\\\$&'));");
  assert.equal(traced(partial, stubs.express, 'regex')?.label, 'req.query.term');
});

test('structuredClone preserves whole-object provenance only for the actual global binding', () => {
  const whole = (body: string) => traced(expressRoute(body), stubs.express, 'mass-assignment')?.whole;
  assert.equal(whole('sink(structuredClone(req.body));'), true);
  assert.equal(whole('sink(globalThis.structuredClone(req.body));'), true);
  assert.equal(whole('sink(structuredClone(req.body.name));'), false);
  assert.equal(whole('const structuredClone = () => "local"; sink(structuredClone(req.body));'), undefined);
  assert.equal(
    whole('const globalThis = {structuredClone: () => "local"}; sink(globalThis.structuredClone(req.body));'),
    undefined,
  );
  assert.equal(traced(expressRoute('sink(globalThis.toString(req.body.name));'), stubs.express), undefined);
  assert.equal(traced(expressRoute('sink(Object.toString(req.body.name));'), stubs.express), undefined);

  const mongooseFiles = {
    ...stubs.express,
    'node_modules/mongoose/index.d.ts': 'export interface Model<T> { create(values: object): Promise<unknown>; }',
  };
  const massAssignSource = (body: string) =>
    [
      "import express from 'express';",
      "import type { Model } from 'mongoose';",
      'declare const User: Model<unknown>;',
      'const app = express();',
      `app.post('/users', async (req, res) => { ${body} });`,
    ].join('\n');
  const cloneFindings = lint(massAssignSource('await User.create(structuredClone(req.body));'), mongooseFiles).filter(
    (f) => f.ruleId === 'mass-assignment',
  );
  assert.equal(cloneFindings.length, 1);
  assert.equal(cloneFindings[0].line, 5);
  assert.equal(
    lint(massAssignSource('await User.create({ name: structuredClone(req.body.name) });'), mongooseFiles).filter(
      (f) => f.ruleId === 'mass-assignment',
    ).length,
    0,
  );
});

test('a spread request body is whole and an unknown sink kind is rejected', () => {
  assert.equal(traced(expressRoute('sink({ ...req.body });'), stubs.express, 'mass-assignment')?.whole, true);
  const unknownKind = 'ftp';
  assert.throws(() => tracedWithKind(expressRoute('sink(req.body);'), unknownKind), /Unknown sink kind: ftp/);
});

test('callers are followed for three hops and a fourth hop stays silent', () => {
  const chain = (functions: string[], entry: string) =>
    expressRoute(`${entry}(req.query.q);`, ['function inner(text: string) { sink(text); }', ...functions].join('\n'));
  assert.equal(traced(chain([], 'inner'))?.hops, 1);
  assert.equal(traced(chain(['function outer(value: string) { inner(value); }'], 'outer'))?.hops, 2);
  const threeHops = chain(
    ['function middle(value: string) { inner(value); }', 'function outer(value: string) { middle(value); }'],
    'outer',
  );
  assert.equal(traced(threeHops)?.hops, 3);
  const fourHops = chain(
    [
      'function mid1(value: string) { inner(value); }',
      'function mid2(value: string) { mid1(value); }',
      'function outer(value: string) { mid2(value); }',
    ],
    'outer',
  );
  assert.equal(traced(fourHops), undefined);
});

test('the trace keeps a request field read after crossing a call boundary', () => {
  const source = expressRoute('format(req.body);', 'function format(payload: any) { sink(payload.profile.name); }');
  const result = traced(source);
  assert.ok(result);
  assert.equal(result.label, 'req.body.profile.name');
  assert.equal(result.hops, 1);
  assert.equal(result.steps.at(-1)?.text, 'payload.profile.name');
});

test('a field destructured after a call hop keeps its request path in the label', () => {
  const destructuredParameter = traced(
    expressRoute('save(req.body);', 'function save({ name }: { name: string }) { sink(`name ${name}`); }'),
  );
  assert.ok(destructuredParameter);
  assert.equal(destructuredParameter.label, 'req.body.name');
  assert.equal(destructuredParameter.hops, 1);
  const destructuredInside = traced(
    expressRoute('save(req.body);', 'function save(payload: any) { const { name } = payload; sink(name); }'),
  );
  assert.ok(destructuredInside);
  assert.equal(destructuredInside.label, 'req.body.name');
  assert.equal(
    traced(expressRoute('save(req.query.q);', 'function save(text: string) { sink(text); }'))?.label,
    'req.query.q',
  );
});

test('a Nest controller value passed to a constructor-injected service reaches the service sink', () => {
  const source = [
    "import { Body, Controller, Post } from '@nestjs/common';",
    sinkDeclaration,
    'class ItemsService { find(term: string) { sink(`SELECT * FROM items WHERE name = ${term}`); } }',
    '@Controller() class ItemsController {',
    '  constructor(private readonly items: ItemsService) {}',
    '  @Post() create(@Body() dto: { name: string }) { return this.items.find(dto.name); }',
    '}',
  ].join('\n');
  for (const files of [stubs.nest, {}]) {
    const result = traced(source, files);
    assert.ok(result);
    assert.equal(result.label, '@Body() dto.name');
    assert.equal(result.hops, 1);
    assert.deepEqual(
      result.steps.map((entry) => entry.text),
      ['@Body() dto: { name: string }', 'this.items.find(dto.name)', 'term: string'],
    );
  }
});

const fastifyStub = {
  'node_modules/fastify/index.d.ts': [
    'export interface FastifyRequest { body: unknown; query: unknown; ip: string; ips?: string[]; protocol: string;',
    '  routerPath: string; raw: { url?: string; headers: Record<string, string> } }',
    'declare function fastify(): { get(path: string, handler: (request: any, reply: any) => unknown): void };',
    'export default fastify;',
  ].join('\n'),
};

test('fastify requests expose proxy-derived fields and the raw Node request, not the route pattern', () => {
  const typed = (expression: string) =>
    traced(
      [
        "import { FastifyRequest } from 'fastify';",
        sinkDeclaration,
        `export function handle(request: FastifyRequest) { sink(${expression}); }`,
      ].join('\n'),
      fastifyStub,
    );
  assert.equal(typed('request.raw.url')?.label, 'request.raw.url');
  assert.equal(typed('request.raw.headers')?.whole, true);
  assert.equal(typed('request.ip')?.label, 'request.ip');
  assert.equal(typed('request.ips')?.whole, true);
  assert.equal(typed('request.protocol')?.label, 'request.protocol');
  assert.equal(typed('request.routerPath'), undefined);
  const route = [
    "import fastify from 'fastify';",
    sinkDeclaration,
    'const app = fastify();',
    "app.get('/items', async (request, reply) => { sink(request.raw.url); });",
  ].join('\n');
  for (const files of [fastifyStub, {}]) assert.equal(traced(route, files)?.label, 'request.raw.url');
});

test('urlControl tells a controlled path from a controlled host', () => {
  const control = (body: string) =>
    withContext(expressRoute(body), stubs.express, (context: SecurityRuleContext, sourceFile: SourceFile) =>
      context.taint.urlControl(sinkArgument(sourceFile)),
    );
  assert.equal(control("sink('https://api.example.com/items/' + req.query.id);")?.part, 'path');
  assert.equal(control('sink(req.query.target);')?.part, 'whole');
  assert.equal(control("sink('https://api.example.com/items');"), undefined);
  assert.equal(control('const destination = `https://${req.query.host}/items`; sink(destination);')?.part, 'host');
  assert.equal(control("const target = new URL('/items', req.query.base); sink(target);")?.part, 'whole');
  assert.equal(control('const target = new URL(req.query.url); sink(target.pathname);')?.part, 'path');
  assert.equal(control('sink(req.query.pathname);')?.part, 'whole');
  assert.equal(control('sink(`/${req.query.target}`);')?.part, 'whole');
});

test('a local const formatter keeps its explicit path prefix in a composed URL', () => {
  const source = expressRoute(
    'const base = formatPath(req.params.team); sink(`${base}/edit`);',
    'const formatPath = (team: string) => { return `/teams/${team}/documents`; };',
  );
  const part = withContext(
    source,
    stubs.express,
    (context: SecurityRuleContext, file) => context.taint.urlControl(sinkArgument(file))?.part,
  );
  assert.equal(part, 'path');
});

test('a formatter with server data still anchors request data appended by its caller', () => {
  const source = expressRoute(
    'const base = formatPath("assigned-team"); sink(`${base}/${req.params.id}`);',
    'const formatPath = (team: string) => `/teams/${team}/documents`;',
  );
  const part = withContext(
    source,
    stubs.express,
    (context: SecurityRuleContext, file) => context.taint.urlControl(sinkArgument(file))?.part,
  );
  assert.equal(part, 'path');
});

test('isUntracedParameter is true only for a parameter with no known source', () => {
  const untraced = (source: string, files: Record<string, string>) =>
    withContext(source, files, (context: SecurityRuleContext, sourceFile: SourceFile) =>
      context.taint.isUntracedParameter(sinkArgument(sourceFile)),
    );
  assert.equal(untraced(`${sinkDeclaration}\nexport function run(text: string) { sink(text); }`, {}), true);
  assert.equal(untraced(expressRoute('sink(req);'), stubs.express), false);
  assert.equal(untraced(`${sinkDeclaration}\nsink('fixed');`, {}), false);
});

test('a request object passed intact to a helper keeps its request fields', () => {
  const source = [
    "import express from 'express';",
    sinkDeclaration,
    'function find(request: { body: { name: string } }) { sink(request.body.name); }',
    'const app = express();',
    "app.get('/items', (req, res) => { find(req); });",
  ].join('\n');
  assert.equal(traced(source)?.hops, 1);
});

test('a cycle does not cache a miss', () => {
  const body = "let a = ''; let b = ''; a = b || req.query.x; b = a; sink(QUERY);";
  assert.ok(traced(expressRoute(body.replace('QUERY', 'a'))));
  assert.ok(traced(expressRoute(body.replace('QUERY', 'b'))));
  const both = expressRoute("let a = ''; let b = ''; a = b || req.query.x; b = a; sink(a); sink(b);");
  const labels = withContext(both, stubs.express, (context: SecurityRuleContext, sourceFile: SourceFile) => {
    const calls: Expression[] = [];
    (function visit(node: Node): void {
      if (ts.isCallExpression(node) && node.expression.getText() === 'sink') calls.push(node.arguments[0]);
      ts.forEachChild(node, visit);
    })(sourceFile);
    return calls.map((call) => Boolean(context.taint.trace(call, 'sql')));
  });
  assert.deepEqual(labels, [true, true]);
});

test('cyclic writes can reuse clean lookups while their dependencies are active', () => {
  const source = expressRoute(
    [
      'const record: Record<string, string> = {};',
      ...Array.from({ length: 7 }, (_, index) => `record.field${index} = record.field${index} || defaultValue();`),
      'sink(record.input);',
    ].join('\n'),
    'declare function defaultValue(): string;',
  );
  withProgram(source, stubs.express, (program: ProgramAdapter, sourceFile: SourceFile) => {
    const checker = program.getTypeChecker();
    let typeLookups = 0;
    const observed: ProgramAdapter = {
      ...program,
      getTypeChecker: () => ({
        ...checker,
        getTypeAtLocation(node: Node) {
          typeLookups++;
          return checker.getTypeAtLocation(node);
        },
      }),
    };
    assert.equal(createTaint(observed).trace(sinkArgument(sourceFile), 'sql'), undefined);
    assert.ok(typeLookups < 700, `revisited too many expressions: ${typeLookups} type lookups`);
  });
});

test('dense clean cycles reuse misses as blockers finish', () => {
  const state: TaintState = { sinkKind: 'sql', hops: 0 };
  for (const size of [7, 10, 13]) {
    const expressions = Array.from({ length: size }, () => ts.factory.createIdentifier('value'));
    let evaluations = 0;
    const resolve = createResolutionCache(() => {
      evaluations++;
      for (const expression of expressions) resolve(expression, state);
      return undefined;
    });
    assert.equal(resolve(expressions[0], state), undefined);
    assert.ok(evaluations <= size, `${size} expressions required ${evaluations} evaluations`);
  }
});

test('a finished clean blocker passes on its dependency on a later source', () => {
  const state: TaintState = { sinkKind: 'sql', hops: 0 };
  const identify = ts.factory.createIdentifier;
  const root = identify('root');
  const outer = identify('outer');
  const middle = identify('middle');
  const inner = identify('inner');
  const reader = identify('reader');
  const source = { parameter: 0, steps: [], hops: 0 } satisfies TaintResult;
  const resolve = createResolutionCache((expression) => {
    if (expression === root) {
      resolve(outer, state);
      return resolve(reader, state);
    }
    if (expression === outer) {
      resolve(middle, state);
      resolve(reader, state);
      return source;
    }
    if (expression === middle) {
      resolve(inner, state);
      return resolve(outer, state);
    }
    return resolve(expression === inner ? middle : inner, state);
  });
  assert.equal(resolve(root, state), source);
});

test('a spread does not hide later fields', () => {
  const source = expressRoute(
    'const o = { ...{ label: req.query.x }, description: req.query.y }; sink(o.description);',
  );
  assert.ok(traced(source));
});

test('a reassigned record uses its later fields', () => {
  const source = expressRoute(
    "let record = { a: req.query.x, b: 'fixed' }; record = { a: 'fixed', b: req.query.y }; sink(record.b);",
  );
  assert.ok(traced(source));
});

test('a lookup that throws does not leave the expression cached as clean', () => {
  const source = expressRoute('sink(req.query.id);');
  withProgram(source, stubs.express, (program: ProgramAdapter, sourceFile: SourceFile) => {
    const checker = program.getTypeChecker();
    let failNextTypeLookup = true;
    const failingOnce: ProgramAdapter = {
      ...program,
      getTypeChecker: () => ({
        ...checker,
        getTypeAtLocation(node: Node) {
          if (!failNextTypeLookup) return checker.getTypeAtLocation(node);
          failNextTypeLookup = false;
          throw new Error('type lookup failed');
        },
      }),
    };
    const taint = createTaint(failingOnce);
    const argument = sinkArgument(sourceFile);
    assert.throws(() => taint.trace(argument, 'sql'), /type lookup failed/);
    assert.ok(taint.trace(argument, 'sql'));
  });
});

test('boxed String receivers on concat produce string results under nosql', () => {
  const source = expressRoute("sink(new String('prefix-').concat(req.body.name));");
  withProgram(source, stubs.express, (program: ProgramAdapter, sourceFile: SourceFile) => {
    const taint = createTaint(program);
    const argument = sinkArgument(sourceFile);
    assert.equal(taint.trace(argument, 'nosql'), undefined);
    assert.ok(taint.trace(argument, 'sql'));
  });
});

test('opt-in caller depth traces one additional layer and stays bounded with many reachable helpers', (context) => {
  const setting = 'LOADWISE_TAINT_CALL_HOPS';
  const original = process.env[setting];
  context.after(() => {
    if (original === undefined) delete process.env[setting];
    else process.env[setting] = original;
  });
  const chain = (hops: number) => {
    const functions = Array.from(
      { length: hops - 1 },
      (_, index) => `function hop${index}(input: unknown) { ${index === 0 ? 'leaf' : 'hop' + (index - 1)}(input); }`,
    );
    return expressRoute(
      `hop${hops - 2}(req.query.filter);`,
      ['function leaf(value: unknown) { sink(value); }', ...functions].join('\n'),
    );
  };
  delete process.env[setting];
  assert.equal(traced(chain(3))?.hops, 3);
  assert.equal(traced(chain(4)), undefined);
  withProgram(chain(4), stubs.express, (program: ProgramAdapter, sourceFile: SourceFile) => {
    const argument = sinkArgument(sourceFile);
    process.env[setting] = '3';
    assert.equal(createTaint(program).trace(argument, 'sql'), undefined);
    process.env[setting] = '4';
    assert.equal(createTaint(program).trace(argument, 'sql')?.hops, 4);
    process.env[setting] = '3';
    assert.equal(createTaint(program).trace(argument, 'sql'), undefined);
  });
  // Return summaries truncated under one limit must not be reused under another.
  const returnChain = expressRoute(
    "sink('x' + relay1(String(req.query.q)));",
    [
      'function relay4(value: string) { return value; }',
      'function relay3(value: string) { return relay4(value); }',
      'function relay2(value: string) { return relay3(value); }',
      'function relay1(value: string) { return relay2(value); }',
    ].join('\n'),
  );
  withProgram(returnChain, stubs.express, (program: ProgramAdapter, sourceFile: SourceFile) => {
    const argument = sinkArgument(sourceFile);
    process.env[setting] = '3';
    assert.equal(createTaint(program).trace(argument, 'sql'), undefined);
    process.env[setting] = '4';
    const trace = createTaint(program).trace(argument, 'sql');
    assert.equal(trace?.label, 'req.query.q');
    // The limit bounds nested return summaries. Hops count caller lookups, not return summaries.
    assert.equal(trace.hops, 0);
    process.env[setting] = '3';
    assert.equal(createTaint(program).trace(argument, 'sql'), undefined);
  });

  process.env[setting] = '4';
  assert.equal(traced(chain(3))?.hops, 3);
  assert.equal(traced(chain(4))?.hops, 4);
  assert.equal(traced(chain(5)), undefined);
  assert.equal(traced(chain(240)), undefined);

  const mongooseFiles = {
    ...stubs.express,
    'node_modules/mongoose/index.d.ts': 'export interface Model<T> { create(values: object): Promise<unknown>; }',
  };
  const fourHopRule = (arg: string) =>
    [
      "import express from 'express';",
      "import type { Model } from 'mongoose';",
      'declare const User: Model<unknown>;',
      'async function leafCreate(data: object) { return User.create(data); }',
      'async function hop0(data: object) { return leafCreate(data); }',
      'async function hop1(data: object) { return hop0(data); }',
      'async function hop2(data: object) { return hop1(data); }',
      'const app = express();',
      `app.post('/users', async (req, res) => { await hop2(${arg}); });`,
    ].join('\n');
  const unsafeFindings = lint(fourHopRule('req.body'), mongooseFiles).filter((f) => f.ruleId === 'mass-assignment');
  assert.equal(unsafeFindings.length, 1);
  assert.equal(unsafeFindings[0].ruleId, 'mass-assignment');
  assert.equal(unsafeFindings[0].line, 4);
  const safeFindings = lint(fourHopRule('{ name: req.body.name }'), mongooseFiles).filter(
    (f) => f.ruleId === 'mass-assignment',
  );
  assert.equal(safeFindings.length, 0);

  for (const invalid of ['2', '5', '3.5', 'unlimited']) {
    process.env[setting] = invalid;
    assert.throws(() => traced(chain(4)), /LOADWISE_TAINT_CALL_HOPS must be 3 or 4/);
  }
});

test('array callbacks that turn every element into a number or keep only numbers drop the taint', () => {
  const tracedLabel = (body: string) => {
    const source = expressRoute(body);
    const untyped = traced(source, {})?.label;
    assert.equal(traced(source)?.label, untyped, 'same result with and without types');
    return untyped;
  };
  assert.equal(tracedLabel("sink(req.body.ids.split(',').map(Number).join(','));"), undefined);
  assert.equal(tracedLabel('sink(req.body.ids.map((id: string) => parseInt(id, 10)).join());'), undefined);
  assert.equal(tracedLabel('sink(req.body.ids.filter(Number.isInteger).join());'), undefined);
  assert.equal(tracedLabel('sink(req.body.ids.filter((id: unknown) => Number.isInteger(id)).join());'), undefined);
  assert.equal(tracedLabel("sink(req.body.ids.filter((id: unknown) => typeof id === 'number').join());"), undefined);
  assert.equal(
    tracedLabel('sink(req.body.ids.filter(async (id: unknown) => Number.isInteger(id)).join());'),
    'req.body.ids',
  );
  assert.equal(
    tracedLabel('sink(req.body.ids.filter(function* (id: unknown) { return Number.isInteger(id); }).join());'),
    'req.body.ids',
  );
  assert.equal(tracedLabel('sink(req.body.ids.map(String).join());'), 'req.body.ids');
  assert.equal(
    tracedLabel('sink(req.body.ids.filter((id: unknown) => Number.isInteger(req.body.n)).join());'),
    'req.body.ids',
  );
  assert.equal(tracedLabel('sink(req.body.ids.map((id: string) => id.trim()).join());'), 'req.body.ids');
});

test('custom map methods do not receive unrelated fields as array elements', () => {
  const body =
    "const operations = { input: req.query.cmd, map(callback: (value: string) => void) { callback('safe'); } }; operations.map(value => sink(value));";
  assert.equal(traced(expressRoute(body)), undefined);
  assert.equal(traced(expressRoute('req.body.items.map(value => sink(value));'))?.label, 'req.body.items');
  assert.equal(traced(expressRoute('[req.query.cmd].map(value => sink(value));'))?.label, 'req.query.cmd');
});
test('erased annotations and coercing comparisons do not validate request values', () => {
  for (const body of [
    'const count: number = req.body.count; sink(count);',
    'const flags = req.body as {mode: "asc" | "desc"}; sink(flags.mode);',
    'const value = req.query.q; if (value == 1) sink(value);',
    'const value = req.query.q; if (value != true) return; sink(value);',
  ])
    assert.ok(traced(expressRoute(body)), body);
  assert.equal(traced(expressRoute('const value=req.query.q; if (value === 1) sink(value);')), undefined);
});

test('inline map results preserve captured request values without tainting constant projections', () => {
  for (const body of [
    'sink([1].map(() => req.query.q));',
    'sink([1].reduce(() => req.query.q, ""));',
    'sink(req.body.items.reduce((text, item) => text + item, ""));',
    'sink(req.body.items.reduceRight((text, item) => item, ""));',
    'sink([1].flatMap(() => { const name = req.query.q; return name; }));',
    'sink(req.body.items.map(function(){ return arguments[0]; }));',
  ])
    assert.ok(traced(expressRoute(body)), body);
  assert.equal(traced(expressRoute('sink(req.body.items.map(() => "?"));')), undefined);
});

test('generic slice and concat do not prove a string for a document filter', () => {
  for (const body of ['sink(req.body.items.slice());', 'sink(req.body.items.concat([]));'])
    assert.ok(traced(expressRoute(body), stubs.express, 'nosql'), body);
  assert.equal(traced(expressRoute('sink(String(req.body.items).slice());'), stubs.express, 'nosql'), undefined);
});
test('return summaries trace rest, spread and defaults without conflating explicit overrides', () => {
  const helpers =
    'function list(...items: string[]) {return items.join();} function fallback(value:string, name=value){return name;} function only(value:string){return value;}';
  for (const body of [
    'sink(list("known",req.query.q));',
    'sink(only(...req.body.items));',
    'sink(fallback(req.query.q));',
  ])
    assert.ok(traced(expressRoute(body, helpers)), body);
  assert.equal(traced(expressRoute('sink(fallback(req.query.q,"fixed"));', helpers)), undefined);
});
test('standard data-preserving operations carry request provenance', () => {
  for (const call of [
    'Object.freeze(req.body)',
    'Object.seal(req.body)',
    'Promise.any(req.body.items)',
    'req.query.q.repeat(2)',
    'req.query.q.charAt(0)',
    'req.body.items.toSorted()',
    'req.body.items.splice(0)',
    'path.posix.join("public",req.query.q)',
  ]) {
    assert.ok(traced(expressRoute('sink(' + call + ');', "import path from 'node:path';")), call);
  }
});
test('LDAP hex callback must encode each matched character including NUL', () => {
  const code =
    "sink(String(req.query.q).replace(/[\\\\*()\\0]/g, (ch) => '\\\\' + ch.charCodeAt(0).toString(16).padStart(2,'0')));";
  assert.equal(traced(expressRoute(code), stubs.express, 'ldap'), undefined);
  const unicodeSets = code.replace('*()', '*\\(\\)').replace('/g,', '/gv,');
  assert.equal(traced(expressRoute(unicodeSets), stubs.express, 'ldap'), undefined);
  assert.ok(traced(expressRoute(code.replace('charCodeAt(0)', 'charCodeAt(1)')), stubs.express, 'ldap'));
});
test('built-in codecs and collection operations carry data with sink-specific URL component handling', () => {
  for (const input of [
    'encodeURIComponent(req.query.q)',
    'atob(req.query.q)',
    'btoa(req.query.q)',
    'escape(req.query.q)',
    'unescape(req.query.q)',
    'req.body.items.reverse()',
    'req.body.items.toReversed()',
    'req.body.items.toSpliced(1,1)',
    'req.body.items.findLast(Boolean)',
    'req.body.items.sort()',
    'req.query.q.match(/./)',
    'req.query.q.matchAll(/./g)',
    '/./.exec(req.query.q)',
  ]) {
    assert.ok(traced(expressRoute('sink(' + input + ');')), input);
  }
  assert.equal(traced(expressRoute('sink(encodeURIComponent(req.query.q));'), stubs.express, 'url'), undefined);
  assert.equal(
    traced(expressRoute('sink(atob(req.query.q));', "function atob(input: string){return 'constant';}")),
    undefined,
  );
});
