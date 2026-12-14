import assert from 'node:assert/strict';
import test from 'node:test';
import { lint, withContext, sinkArgument, stubs } from './helpers.js';
import { ts } from '../../lib/shared/analysis/compiler.js';
import { isNumericCall } from '../../lib/security/taint/sanitizers.js';
import type { SourceFile } from 'typescript';
import type { SecurityRuleContext } from '../../lib/shared/types.js';
import type { Finding } from '../../lib/shared/types.js';

function secRules(source: string) {
  return lint(source).map((finding: Finding) => ({
    ruleId: finding.ruleId,
    line: finding.line,
    contextual: Boolean(finding.contextualReason),
  }));
}

test('open-redirect: fixed relative paths with tainted query/hash and allowlist/origin checks are clean', () => {
  const safe = [
    "import express from 'express';",
    'const app = express();',
    'const ALLOWED = ["https://app.example.com"];',
    "app.get('/login', (req, res) => {",
    '  const next = String(req.query.next);',
    '  res.redirect(`/dashboard?next=${encodeURIComponent(next)}`);',
    "  res.redirect('/home#' + next);",
    '  if (ALLOWED.includes(next)) res.redirect(next);',
    '  const parsed = new URL(next);',
    '  if (parsed.origin === "https://app.example.com") res.redirect(next);',
    '});',
  ].join('\n');
  assert.deepEqual(
    secRules(safe).filter((f) => f.ruleId === 'open-redirect'),
    [],
  );
});

test('path-traversal: slash regex guard and path.resolve(base) prefix check are clean', () => {
  const safe = [
    "import express from 'express';",
    "import fs from 'node:fs';",
    "import path from 'node:path';",
    'const app = express();',
    "const base = path.resolve('/srv/uploads');",
    "app.get('/file', (req, res) => {",
    '  const name = String(req.query.name);',
    '  if (/[/\\\\]/.test(name)) return res.status(400).end();',
    '  const target = path.resolve(base, name);',
    '  if (!target.startsWith(path.resolve(base) + path.sep)) return res.status(403).end();',
    '  fs.readFileSync(target);',
    '});',
  ].join('\n');
  assert.deepEqual(
    secRules(safe).filter((f) => f.ruleId === 'path-traversal'),
    [],
  );
});

test('taint engine: tracks 3-hop propagation, object spread, Object.assign, Promise.resolve, and array map', () => {
  const code = [
    "import express from 'express';",
    "import { exec } from 'node:child_process';",
    'const app = express();',
    'function hop3(v: string) { exec(v); }',
    'function hop2(v: string) { hop3(v); }',
    'function hop1(v: string) { hop2(v); }',
    "app.post('/run', async (req, res) => {",
    '  const spread = { ...req.body };',
    '  const assigned = Object.assign({}, spread);',
    '  const resolved = await Promise.resolve(assigned.cmd);',
    '  const mapped = [resolved].map((x) => x).join("");',
    '  hop1(mapped);',
    '  res.end();',
    '});',
  ].join('\n');
  const findings = secRules(code).filter((f) => f.ruleId === 'command-injection');
  assert.equal(findings.length, 1);
  assert.equal(findings[0].line, 4);
});

test('taint sources: recognizes h3, GraphQL resolver args, and Socket.IO/ws handlers', () => {
  const code = [
    "import { exec } from 'node:child_process';",
    "import { readBody } from 'h3';",
    'export const resolvers = {',
    '  Mutation: {',
    '    runTool: (_parent: unknown, args: { cmd: string }) => {',
    '      exec(args.cmd);',
    '    },',
    '  },',
    '};',
    'export function setupSocket(socket: { on(ev: string, fn: (data: string) => void): void }) {',
    "  socket.on('cmd', (data) => { exec(data); });",
    '}',
    'export async function h3Handler(event: unknown) {',
    '  const body = await readBody(event);',
    '  exec(body.cmd);',
    '}',
  ].join('\n');
  const findings = secRules(code).filter((f) => f.ruleId === 'command-injection');
  assert.deepEqual(
    findings.map((f) => f.line),
    [6, 11, 15],
  );
});

test('taint sources trace Oak request reads through proven Router and Context imports', () => {
  const source = [
    "import { Router as OakRouter } from 'jsr:@oak/oak/router';",
    "import type { Context as OakContext } from 'jsr:@oak/oak/context';",
    "import type { RouterContext } from '@oak/oak/router';",
    "import type { Context as OtherContext } from './context.js';",
    "import * as Oak from '@oakserver/oak';",
    'const router = new OakRouter();',
    "router.post('/entries/:id', async (incoming) => {",
    '  fromRoute(incoming.params.id);',
    "  fromQuery(incoming.request.url.searchParams.get('filter'));",
    "  fromHeader(incoming.request.headers.get('accept'));",
    '  const document = await incoming.request.body.json();',
    '  fromJson(document.name);',
    '  fromState(incoming.state.name);',
    '});',
    'async function provider(input: OakContext) { fromTypedContext(await input.request.body.text()); fromPlainParams(input.params.id); }',
    "function discovered(input: RouterContext<'/entries/:id'>) { fromTypedRouter(input.params.id); }",
    'function lookalike(input: OtherContext) { fromOther(input.request.body.json()); }',
    'class Router { get(...args: unknown[]) {} }',
    'const other = new Router();',
    "other.get('/same', (input) => fromLookalike(input.request.url.searchParams.get('filter')));",
    "new Oak.Router().get('/names', (input) => fromNamespace(input.params.name));",
    "new OakRouter.Router().get('/names', (input) => fromWrongExport(input.params.name));",
  ].join('\n');
  const reads = [
    'fromRoute',
    'fromQuery',
    'fromHeader',
    'fromJson',
    'fromTypedContext',
    'fromTypedRouter',
    'fromNamespace',
  ];
  const controls = ['fromState', 'fromOther', 'fromLookalike', 'fromWrongExport', 'fromPlainParams'];
  withContext(source, {}, (context, file) => {
    for (const name of reads) assert.ok(context.taint.trace(sinkArgument(file, name), 'code'), name);
    for (const name of controls) assert.equal(context.taint.trace(sinkArgument(file, name), 'code'), undefined, name);
  });
});

test('Oak request sources trigger command-injection findings and safe handlers stay clean', () => {
  const buggy = [
    "import { Router as OakRouter } from 'jsr:@oak/oak/router';",
    "import { exec } from 'node:child_process';",
    'const router = new OakRouter();',
    "router.post('/entries/:id', (incoming) => {",
    '  exec(incoming.params.id);',
    '});',
  ].join('\n');
  const findings = secRules(buggy).filter((f) => f.ruleId === 'command-injection');
  assert.equal(findings.length, 1);
  assert.equal(findings[0].ruleId, 'command-injection');
  assert.equal(findings[0].line, 5);

  const safe = [
    "import { Router as OakRouter } from 'jsr:@oak/oak/router';",
    "import { exec } from 'node:child_process';",
    'const router = new OakRouter();',
    "router.post('/entries/:id', (incoming) => {",
    '  const id = incoming.params.id;',
    "  if (id) exec('echo ok');",
    '});',
  ].join('\n');
  assert.deepEqual(
    secRules(safe).filter((f) => f.ruleId === 'command-injection'),
    [],
  );
});

function routeLines(body: string, ruleId: string, preamble: string[] = []) {
  const source = [
    "import express from 'express';",
    "import { exec } from 'node:child_process';",
    "import fs from 'node:fs';",
    "import path from 'node:path';",
    ...preamble,
    'const app = express();',
    `app.get('/run', (req, res) => { ${body} });`,
  ].join('\n');
  return secRules(source)
    .filter((finding) => finding.ruleId === ruleId)
    .map((finding) => finding.line);
}

test('request sources survive selected defaults, rest arguments and local destructuring writes', () => {
  const cases: [string, boolean][] = [
    ['const { label = req.body.label } = {}; exec(label);', true],
    ["const { label = req.body.label } = { label: 'local' }; exec(label);", false],
    ['function read(label = req.body.label) { exec(label); } read();', true],
    ["function read(label = req.body.label) { exec(label); } read('local');", false],
    ["function read(...parts: string[]) { exec(parts[1]); } read('local', req.body.label);", true],
    ["function read(...parts: string[]) { exec(parts[0]); } read('local', req.body.label);", false],
    ['let label; ({ label } = { label: req.body.label }); exec(label);', true],
    ['let label; exec(label); ({ label } = { label: req.body.label });', false],
    [
      "function read(first: string, label = first) { exec(label); } read(req.body.label, 'local'); read('local');",
      false,
    ],
    ["function read(...parts: string[]) { const [first] = parts; exec(first); } read('local', req.body.label);", false],
    ["function read(...parts: string[]) { const [, next] = parts; exec(next); } read('local', req.body.label);", true],
    ["let label; ({ label } = { label: req.body.label }); ({ label } = { label: 'local' }); exec(label);", false],
  ];
  for (const [body, expected] of cases)
    assert.deepEqual(routeLines(body, 'command-injection'), expected ? [6] : [], body);
});

test('tagged templates and URLSearchParams aliases retain request values', () => {
  for (const body of [
    'exec(String.raw`${req.query.cmd}`);',
    'exec(custom`${req.query.cmd}`);',
    "const params = new URL(req.url).searchParams; exec(params.get('cmd'));",
    "const params = new URLSearchParams(req.query); const alias = params; exec(alias.getAll('cmd')[0]);",
  ])
    assert.deepEqual(routeLines(body, 'command-injection'), [6], body);
  assert.deepEqual(
    routeLines("const params = new URLSearchParams('a=b'); exec(params.get('a'));", 'command-injection'),
    [],
  );
  assert.deepEqual(
    routeLines("const params = new Params(req.query); exec(params.get('a'));", 'command-injection', [
      "import { URLSearchParams as Params } from 'node:url';",
    ]),
    [7],
  );
});

test('an outer object mutation invalidates a guard inside a closure', () => {
  const body = (change: string) =>
    `const input = { cmd: req.body.cmd }; function mutate() { ${change} } function run() { if (input.cmd === 'ok') { mutate(); exec(input.cmd); } } run();`;
  assert.deepEqual(routeLines(body('input.cmd = req.body.other;'), 'command-injection'), [6]);
  assert.deepEqual(routeLines(body('input.other = req.body.other;'), 'command-injection'), []);
});

test('object rest preserves unknown spread fields and excludes removed and explicitly safe fields', () => {
  const body = "const row = { ...req.body, safe: 'local' }; const { removed, ...rest } = row;";
  assert.deepEqual(routeLines(`${body} exec(rest.other);`, 'command-injection'), [6]);
  assert.deepEqual(routeLines(`${body} exec(rest.safe); exec(rest.removed);`, 'command-injection'), []);
  assert.deepEqual(
    routeLines("const { safe, ...rest } = { ...req.body, safe: 'local' }; exec(rest.name);", 'command-injection'),
    [6],
  );
});

test('destructuring writes select the assigned field even inside conditional blocks', () => {
  const cases: [string, boolean][] = [
    ["let label = 'local'; if (req.body.flag) { ({ label } = req.body); } exec(label);", true],
    ["let { label } = { label: 'local' }; if (req.body.flag) { ({ label } = req.body); } exec(label);", true],
    ['let label; [label] = [req.body.name]; exec(label);', true],
    ["let label; [label] = ['local', req.body.name]; exec(label);", false],
    [
      "let label; if (req.body.flag) { ({ nested: [, label] } = { nested: ['local', req.body.name] }); } exec(label);",
      true,
    ],
    [
      "let label; if (req.body.flag) { ({ nested: [label] } = { nested: ['local', req.body.name] }); } exec(label);",
      false,
    ],
    ["let label; if (req.body.flag) { ({ label } = { label: 'local', other: req.body.name }); } exec(label);", false],
    ["let label; if (req.body.flag) { ({ label } = req.body); } label = 'local'; exec(label);", false],
    ['let label; exec(label); [label] = [req.body.name];', false],
  ];
  for (const [body, expected] of cases)
    assert.deepEqual(routeLines(body, 'command-injection'), expected ? [6] : [], body);
});

test('the final direct write controls projected bindings and array rest indices start at zero', () => {
  function trace(body: string) {
    const source =
      "import express from 'express'; const app = express(); declare function sink(value: unknown): void; app.post('/', (req, res) => { " +
      body +
      ' });';
    return withContext(source, stubs.express, (context, file) => context.taint.trace(sinkArgument(file), 'code'));
  }
  assert.ok(trace('let { label = req.body.label } = {}; sink(label);'));
  assert.equal(Boolean(trace("let { label = req.body.label } = {}; label = 'local'; sink(label);")), false);
  assert.equal(
    Boolean(trace("let label; ({ label } = { label: req.body.label }); label = 'local'; sink(label);")),
    false,
  );
  assert.ok(trace("let label; ({ label } = { label: 'local' }); label = req.body.label; sink(label);"));
  assert.ok(
    trace("let label; ({ label } = { label: 'local' }); if (req.body.flag) label = req.body.label; sink(label);"),
  );
  const read = (index: number) =>
    `function read(...parts: string[]) { const [, ...tail] = parts; sink(tail[${index}]); } read('head', req.body.label, 'local');`;
  assert.equal(
    Boolean(trace("({ label } = { label: req.body.label }); var { label } = { label: 'local' }; sink(label);")),
    false,
  );
  assert.ok(trace("var { label } = { label: 'local' }; ({ label } = { label: req.body.label }); sink(label);"));
  assert.equal(
    Boolean(trace("({ label } = { label: 'local' }); if (false) { var { label } = req.body; } sink(label);")),
    false,
  );
  assert.ok(
    trace("({ label } = { label: req.body.label }); if (false) { var { label } = { label: 'local' }; } sink(label);"),
  );
  assert.ok(trace("({ label } = { label: 'local' }); if (req.body.flag) { var { label } = req.body; } sink(label);"));
  assert.equal(
    Boolean(
      trace("({ label } = { label: req.body.label }); if (true) { var { label } = { label: 'local' }; } sink(label);"),
    ),
    false,
  );
  assert.equal(
    Boolean(
      trace(
        "({ label } = { label: req.body.label }); do { var { label } = { label: 'local' }; } while (false); sink(label);",
      ),
    ),
    false,
  );
  assert.ok(trace("({ label } = { label: 'local' }); do { var { label } = req.body; } while (false); sink(label);"));
  assert.ok(
    trace(
      "({ label } = { label: req.body.label }); do { if (req.body.flag) break; var { label } = { label: 'local' }; } while (false); sink(label);",
    ),
  );
  assert.equal(
    Boolean(
      trace(
        "({ label } = { label: req.body.label }); do { const marker = 1; var { label } = { label: 'local' }; } while (false); sink(label);",
      ),
    ),
    false,
  );
  assert.equal(
    Boolean(trace("({ label } = { label: 'local' }); while (false) { var { label } = req.body; } sink(label);")),
    false,
  );
  const objectRest = (index: number) =>
    `function read(...parts: string[]) { const {0: omitted, ...tail} = parts; sink(tail[${index}]); } read(req.body.first, req.body.second);`;
  assert.equal(Boolean(trace(objectRest(0))), false);
  assert.ok(trace(objectRest(1)));
  assert.ok(trace(read(0)));
  assert.equal(Boolean(trace(read(1))), false);
});

test('a destructuring rebind keeps later field writes and possible hoisted initializers', () => {
  const rebind = "let record = { name: 'a' }; ({ record } = { record: { name: 'b' } });";
  const local = "({ label } = { label: 'local' });";
  const request = '({ label } = { label: req.body.label });';
  const cases: [string, boolean][] = [
    [`${rebind} record.name = req.body.name; exec(record.name);`, true],
    [`${rebind} if (req.body.flag) record.name = req.body.name; exec(record.name);`, true],
    [`${rebind} function fill() { record.name = req.body.name; } fill(); exec(record.name);`, true],
    [`${rebind} record.other = req.body.name; exec(record.name);`, false],
    [`${rebind} exec(record.name); record.name = req.body.name;`, false],
    [
      "let record = { name: 'a' }; record.name = req.body.name; ({ record } = { record: { name: 'b' } }); exec(record.name);",
      false,
    ],
    [
      "let record = { name: 'a' }; record.name = req.body.name; const run = () => { ({ record } = { record: { name: 'b' } }); exec(record.name); }; run();",
      false,
    ],
    [`${local} if (req.body.flag) { var label = req.body.label; } exec(label);`, true],
    [`${local} if (false) { var label = req.body.label; } exec(label);`, false],
    [`${request} if (req.body.flag) { var label = 'other'; } exec(label);`, true],
    [`${request} var label = 'other'; exec(label);`, false],
    [`${local} for (var label = req.body.label; req.body.flag; ) break; exec(label);`, true],
    [`${request} for (var label = 'other'; req.body.flag; ) break; exec(label);`, false],
    [`${request} for (var label = 'other'; false; ) break; exec(label);`, false],
    [`${local} for (var label of req.body.labels) break; exec(label);`, true],
    [`${local} for (var { label } of req.body.labels) break; exec(label);`, true],
    [`${request} for (var label of ['other']) break; exec(label);`, true],
    [`${request} for (var label of ['other']) exec(label);`, false],
    [`${local} for (var label of req.body.labels) exec(label);`, true],
  ];
  const wrong = cases.filter(([body, expected]) => routeLines(body, 'command-injection').length > 0 !== expected);
  assert.deepEqual(wrong, []);
});

test('a local Number shadow does not make Number.isInteger a guard', () => {
  const shadowed = 'const Number = { isInteger: (_value: unknown) => true }; const cmd = String(req.query.cmd);';
  assert.equal(routeLines(`${shadowed} if (!Number.isInteger(cmd)) return; exec(cmd);`, 'command-injection').length, 1);
  assert.equal(
    routeLines('const cmd = String(req.query.cmd); if (!Number.isInteger(cmd)) return; exec(cmd);', 'command-injection')
      .length,
    0,
  );
});

test('logical assignments carry request data into a later sink', () => {
  // Each start value lets the operator assign: `''` is falsy, `undefined` nullish, `'echo'` truthy.
  const startValues: Record<string, string> = { '||=': "''", '??=': 'undefined', '&&=': "'echo'" };
  for (const [operator, start] of Object.entries(startValues)) {
    const body = `let cmd: string | undefined = ${start}; cmd ${operator} String(req.query.cmd); exec(cmd);`;
    assert.equal(routeLines(body, 'command-injection').length, 1, operator);
  }
});

test('a map callback that reads the array argument keeps the receiver taint', () => {
  const read = 'exec(req.body.items.map((_item: string, index: number, all: string[]) => all[index]).join(","));';
  assert.equal(routeLines(read, 'command-injection').length, 1);
  const placeholders = 'exec(req.body.items.map((_item: string, index: number) => "$" + index).join(","));';
  assert.equal(routeLines(placeholders, 'command-injection').length, 0);
});

test('separator character classes do not exclude dot-only path components', () => {
  const negated =
    'const name = String(req.query.name); if (/[^a-z/]/.test(name)) return; fs.readFileSync(path.join("/srv", name));';
  assert.equal(routeLines(negated, 'path-traversal').length, 1);
  // `String.raw` keeps both backslashes, so the fixture's regex is the valid `/[/\\]/`.
  const positive = String.raw`const name = String(req.query.name); if (/[/\\]/.test(name)) return; fs.readFileSync(path.join("/srv", name));`;
  assert.deepEqual(routeLines(positive, 'path-traversal'), [6]);
});

test('an allowlist guard on an outer binding does not cover a shadowing inner binding', () => {
  const body =
    'const label = String(req.query.l); if (ALLOWED.includes(label)) { const label = String(req.query.x); exec(label); }';
  assert.equal(routeLines(body, 'command-injection', ["const ALLOWED = ['a', 'b'];"]).length, 1);
  const same = 'const label = String(req.query.l); if (ALLOWED.includes(label)) { exec(label); }';
  assert.equal(routeLines(same, 'command-injection', ["const ALLOWED = ['a', 'b'];"]).length, 0);
});

function urlControlOf(body: string) {
  const source = [
    "import express from 'express';",
    'declare function sink(value: unknown): void;',
    'const app = express();',
    `app.get('/go', (req, res) => { ${body} });`,
  ].join('\n');
  return withContext(source, stubs.express, (context: SecurityRuleContext, sourceFile: SourceFile) =>
    context.taint.urlControl(sinkArgument(sourceFile)),
  );
}

test('urlControl keeps the trace of a value built with += after a single plain assignment', () => {
  const control = urlControlOf("let target = ''; target = 'https://'; target += String(req.query.host); sink(target);");
  assert.equal(control?.part, 'whole');
});

test('urlControl reads adjacent literals as one origin before choosing between input and base', () => {
  const control = urlControlOf(
    "const target = new URL('https://' + 'example.test/' + String(req.query.segment), String(req.query.base)); sink(target);",
  );
  assert.equal(control?.part, 'path');
  const relative = urlControlOf(
    "const target = new URL('items/' + String(req.query.segment), String(req.query.base)); sink(target);",
  );
  assert.equal(relative?.part, 'whole');
});

test('JSON.parse of a whole request body stays an operator object for a Mongo filter', () => {
  const source = (body: string) =>
    [
      "import express from 'express';",
      "import mongoose from 'mongoose';",
      "const User = mongoose.model('User', {});",
      'const app = express();',
      `app.post('/find', async (req, res) => { ${body} });`,
    ].join('\n');
  const files = {
    'node_modules/mongoose/index.d.ts': [
      'export interface Model<T> { find(filter?: object): unknown }',
      'declare const mongoose: { model(name: string, schema?: unknown): Model<unknown> }; export default mongoose;',
    ].join('\n'),
  };
  const nosqlFindings = (body: string) =>
    lint(source(body), { ...stubs.express, ...files }).filter(
      (finding: Finding) => finding.ruleId === 'nosql-operator-injection',
    );
  assert.equal(nosqlFindings('await User.find(JSON.parse(req.body));').length, 1);
  assert.equal(nosqlFindings('await User.find({ name: String(req.body.name) });').length, 0);
});

test('a shadowed numeric helper is not a numeric sanitizer', () => {
  const isNumeric = (source: string) =>
    withContext(source, {}, (context: SecurityRuleContext, sourceFile: SourceFile) => {
      const call = sinkArgument(sourceFile);
      return ts.isCallExpression(call) && isNumericCall(call, context.checker);
    });
  const declaration = 'declare function sink(value: unknown): void; declare const raw: string;';
  assert.equal(isNumeric(`${declaration} sink(parseInt(raw));`), true);
  assert.equal(isNumeric(`${declaration} sink(Number.parseFloat(raw));`), true);
  assert.equal(isNumeric(`${declaration} const parseInt = (value: string) => value; sink(parseInt(raw));`), false);
  assert.equal(
    isNumeric(`${declaration} const Math = { floor: (value: string) => value }; sink(Math.floor(raw));`),
    false,
  );
});

test('a compound assignment written as the sink argument carries request data', () => {
  assert.equal(routeLines("let cmd = 'ls '; exec(cmd += String(req.query.cmd));", 'command-injection').length, 1);
  assert.equal(routeLines("let cmd = 'ls '; exec(cmd += ' -l');", 'command-injection').length, 0);
});

test('a getter over a spread field keeps the field tainted, a clean data property does not', () => {
  const base = 'const base = { cmd: String(req.query.cmd) };';
  const getter = `${base} const options = { ...base, get cmd() { return String(req.query.cmd); } }; exec(options.cmd);`;
  assert.equal(routeLines(getter, 'command-injection').length, 1);
  const clean = `${base} const options = { ...base, cmd: 'safe' }; exec(options.cmd);`;
  assert.equal(routeLines(clean, 'command-injection').length, 0);
});

test('a field written after an object literal initializer carries its own taint', () => {
  const tainted =
    'const record: Record<string, string> = { other: String(req.query.o) }; record.name = String(req.query.n); exec(record.name);';
  assert.equal(routeLines(tainted, 'command-injection').length, 1);
  const fromEmpty =
    "const record: Record<string, string> = {}; record['name'] = String(req.query.n); exec(record.name);";
  assert.equal(routeLines(fromEmpty, 'command-injection').length, 1);
  const otherField =
    "const record: Record<string, string> = {}; record.name = 'safe'; record.other = String(req.query.o); exec(record.name);";
  assert.equal(routeLines(otherField, 'command-injection').length, 0);
});

test('a nested field write that may not run keeps the initializer taint, a plain overwrite clears it', () => {
  const declared = 'const record: { nested: Record<string, string> } = { nested: { cmd: String(req.query.c) } };';
  const conditional = `${declared} if (req.query.replace) record.nested = { other: String(req.query.o) }; exec(record.nested.cmd);`;
  assert.equal(routeLines(conditional, 'command-injection').length, 1);
  const logical = `${declared} record.nested ||= { other: String(req.query.o) }; exec(record.nested.cmd);`;
  assert.equal(routeLines(logical, 'command-injection').length, 1);
  const overwritten = `${declared} record.nested = { other: String(req.query.o) }; exec(record.nested.cmd);`;
  assert.equal(routeLines(overwritten, 'command-injection').length, 0);
});

test('local record field updates preserve order and unknown spread fields', () => {
  const cases: [string, boolean][] = [
    ["const row = { nested: { title: 'local' } }; row.nested.title = req.body.label; exec(row.nested.title);", true],
    ['const row = Object.create(null); row.title = req.body.label; exec(row.title);', true],
    ["const row = { title: req.body.label }; row.title = 'local'; exec(row.title);", false],
    ["const row = { title: req.body.label }; if (req.query.keep) row.title = 'local'; exec(row.title);", true],
    ["const row = { title: req.body.label }; exec(row.title); row.title = 'local';", true],
    [
      "const row = { nested: { title: 'local' } }; if (req.query.run) { exec(row.nested.title); } row.nested.title = req.body.label;",
      false,
    ],
    [
      "const row = { nested: { title: 'local' } }; row.nested.title = req.body.label; if (req.query.run) { exec(row.nested.title); }",
      true,
    ],
    [
      "const row = { nested: { title: 'local' } }; const run = () => exec(row.nested.title); row.nested.title = req.body.label; run();",
      true,
    ],
    [
      "for (let iteration = 0; iteration < 2; iteration++) { if (iteration > 0) { exec(row.nested.title); } var row = { nested: { title: 'local' } }; row.nested.title = req.body.label; }",
      true,
    ],
    [
      "for (let iteration = 0; iteration < 2; iteration++) { if (iteration > 0) { exec(row.nested.title); } var row = { nested: { title: 'local' } }; row.nested.title = req.body.label; row.nested.title = 'local'; }",
      false,
    ],
    [
      "for (let iteration = 0; iteration < 2; iteration++) { var row = { nested: { title: 'local' } }; if (iteration > 0) { exec(row.nested.title); } row.nested.title = req.body.label; }",
      false,
    ],
    [
      "for (let iteration = 0; iteration < 2; iteration++) { row.nested.title = 'local'; if (iteration > 0) { exec(row.nested.title); } var row = { nested: { title: 'local' } }; row.nested.title = req.body.label; }",
      false,
    ],
    [
      "for (let iteration = 0; iteration < 2; iteration++) { if (req.query.run) { row.nested.title = 'local'; } if (iteration > 0) { exec(row.nested.title); } var row = { nested: { title: 'local' } }; row.nested.title = req.body.label; }",
      true,
    ],
    ["const row = { ...req.body, title: 'local' }; exec(row.title);", false],
    ["const row = { ...req.body, title: 'local' }; exec(row.other);", true],
    ["const row = { title: 'local', ...req.body }; exec(row.title);", true],
    [
      "const row = { title: req.body.label }; const alias = row; row.title = 'local'; configure(alias); exec(row.title);",
      true,
    ],
    ["const row = { ...req.body, title: 'local' }; const alias = row; configure(alias); exec(row.title);", true],
  ];
  for (const [body, expected] of cases)
    assert.deepEqual(routeLines(body, 'command-injection'), expected ? [6] : [], body);
});

test('a let reassignment keeps nested fields from both an earlier field write and the new literal', () => {
  const body =
    'let record: Record<string, Record<string, string>> = {}; record.nested = { other: String(req.query.other) }; record = { nested: { cmd: String(req.query.cmd) } }; exec(record.nested.cmd);';
  assert.equal(routeLines(body, 'command-injection').length, 1);
});

test('reassigning a let object with a value of unknown fields taints every field', () => {
  const body = 'let record = { other: String(req.query.o) }; record = req.body; exec(record.name);';
  assert.equal(routeLines(body, 'command-injection').length, 1);
});

test('a segment allowlist test with an early return or throw closes a path sink', () => {
  const guard = (check: string, exit: string, read = "fs.readFileSync('/data/' + name)") =>
    `const name = String(req.query.name); if (${check}) { ${exit} } ${read};`;
  const segment = '/^[a-zA-Z0-9 _#~-]+$/';
  assert.equal(routeLines(guard(`!${segment}.test(name)`, 'return;'), 'path-traversal').length, 0);
  assert.equal(routeLines(guard(`!${segment}.test(name)`, "throw new Error('bad');"), 'path-traversal').length, 0);
  assert.equal(
    routeLines(guard(`!${segment}.test(name)`, 'res.status(400).end(); return;'), 'path-traversal').length,
    0,
  );
  // Negative: a class that admits a path separator, drive colon, or lone dot segment, a mutated regex, a guard that does not stop the flow, a mismatched check.
  assert.equal(routeLines(guard('!/^[a-zA-Z0-9 _.#~-]+$/.test(name)', 'return;'), 'path-traversal').length, 1);
  assert.equal(routeLines(guard('!/^[a-z0-9_./-]+$/.test(name)', 'return;'), 'path-traversal').length, 1);
  assert.equal(routeLines(guard('!/^[\\w:]+$/.test(name)', 'return;'), 'path-traversal').length, 1);
  assert.equal(
    routeLines(
      "const name = String(req.query.name); const pattern = /^[a-z]+$/; pattern.compile('^.*$'); if (!pattern.test(name)) { return; } fs.readFileSync('/data/' + name);",
      'path-traversal',
    ).length,
    1,
  );
  assert.equal(routeLines(guard(`!${segment}.test(name)`, 'console.log(1);'), 'path-traversal').length, 1);
  assert.equal(routeLines(guard(`${segment}.test(name)`, 'return;'), 'path-traversal').length, 1);
});

test('a joi pattern validation closes an XPath sink only when it leaves out quotes', () => {
  const preamble = ["import * as xpath from 'xpath';", "import * as joi from 'joi';"];
  const validated = (pattern: string) =>
    `const { error, value } = joi.string().pattern(${pattern}).required().validate(String(req.query.name)); if (error) { return; } xpath.select("//user[name='" + value + "']", doc);`;
  assert.equal(routeLines(validated('/^[a-zA-Z0-9_.%~-]+$/'), 'xpath-injection', preamble).length, 0);
  assert.equal(routeLines(validated("/^[a-zA-Z0-9_.%~'-]+$/"), 'xpath-injection', preamble).length, 1);
  assert.equal(routeLines(validated('/^[\\w ]+$/'), 'xpath-injection', preamble).length, 1);
  assert.equal(routeLines(validated('/[a-z]+/'), 'xpath-injection', preamble).length, 1);
});

test('GraphQL resolver: the parent parameter is not a source, only args is', () => {
  const code = [
    "import { exec } from 'node:child_process';",
    'export const resolvers = {',
    '  Query: {',
    '    parentOnly: (root: string, args: { id: string }) => {',
    '      exec(root);',
    '    },',
    '    fromArgs: (root: { id: string }, args: { cmd: string }) => {',
    '      exec(args.cmd);',
    '    },',
    '  },',
    '};',
    'export function runIn(root: string, args: string) {',
    '  exec(root + args);',
    '}',
    'export const runWith = (root: string, args: { cmd: string }) => {',
    '  exec(args.cmd);',
    '};',
  ].join('\n');
  const findings = secRules(code).filter((f) => f.ruleId === 'command-injection' && !f.contextual);
  assert.deepEqual(
    findings.map((f) => f.line),
    [8],
  );
});

test('taint guards recognise allowlist and equality checks on stable member expressions', () => {
  const guarded = [
    "import { exec } from 'node:child_process';",
    "const allowedDirs = ['logs', 'tmp'];",
    "const allowedThemes = new Set(['light', 'dark']);",
    'app.get("/a", (req, res) => {',
    '  if (allowedDirs.includes(req.query.dir as string)) exec(`ls ${req.query.dir}`);',
    '  if (req.query.dir === "logs") exec(`ls ${req.query.dir}`);',
    '  if (allowedThemes.has(req.body.theme)) app.locals.theme = req.body.theme;',
    '  if (!allowedThemes.has(req.body.theme2)) return res.status(400).end();',
    '  app.locals.theme2 = req.body.theme2;',
    '  if (req.body.theme3 === "dark") app.locals.theme3 = req.body.theme3;',
    '  if (allowedDirs.includes(req.query.dir as string)) { req.user = "alice"; exec(`ls ${req.query.dir}`); }',
    '  if (allowedDirs.includes(req.query.dir as string)) { let copy = req.query.dir; copy = "other"; exec(`ls ${req.query.dir}`); }',
    '  if (allowedDirs.includes(req.query.dir as string)) { Object.assign(req.query, { other: "x" }); exec(`ls ${req.query.dir}`); }',
    '  res.end();',
    '});',
    'app.get("/bad", (req, res) => {',
    '  if (allowedDirs.includes(req.query.dir as string)) exec(`ls ${req.query.other}`);',
    '  if (allowedDirs.includes(req.query.dir as string)) {',
    '    req.query.dir = req.body.x;',
    '    exec(`ls ${req.query.dir}`);',
    '  }',
    '  if (allowedDirs.includes(req.query.dir as string)) {',
    '    const alias = req.query;',
    '    alias.dir = req.body.x;',
    '    exec(`ls ${req.query.dir}`);',
    '  }',
    '  if (allowedDirs.includes(req.query.dir as string)) {',
    '    req.query[req.body.key] = req.body.x;',
    '    exec(`ls ${req.query.dir}`);',
    '  }',
    '  res.end();',
    '});',
  ].join('\n');
  const findings = secRules(guarded);
  const commandFindings = findings.filter((finding) => finding.ruleId === 'command-injection' && !finding.contextual);
  const trustFindings = findings.filter(
    (finding) => finding.ruleId === 'trust-boundary-violation' && !finding.contextual,
  );
  assert.deepEqual(
    commandFindings.map((finding) => finding.line),
    [17, 20, 25, 29],
  );
  assert.deepEqual(trustFindings, []);
});
