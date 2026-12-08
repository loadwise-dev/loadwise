// reflected-xss-response for Hono `c.html`, the Web `Response`, h3 handlers and NestJS route returns.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { findingsOf } from './exposure-helpers.js';
import { sourceFileNamed } from './helpers.js';
import { withProgram } from '../performance/helpers.js';
import { analyzeFile } from '../../lib/security/analyze.js';
import { ts } from '../../lib/performance/engine/compiler.js';
import { createTaint } from '../../lib/security/taint/index.js';
import type { ProgramAdapter } from '../../lib/shared/types.js';
import type { LocatedFinding } from '../types/security.js';

const ruleId = 'reflected-xss-response';
const isDefault = (finding: LocatedFinding) => !finding.contextualReason;

const nestStub = {
  'node_modules/@nestjs/common/index.d.ts': [
    'export declare function Controller(path?: string): ClassDecorator;',
    'export declare function Get(path?: string): MethodDecorator;',
    'export declare function Next(): ParameterDecorator;',
    'export declare function Header(name: string, value: string): MethodDecorator;',
    'export declare function Render(template: string): MethodDecorator;',
    'export declare function Query(property?: string): ParameterDecorator;',
    'export declare function Res(options?: { passthrough?: boolean }): ParameterDecorator;',
  ].join('\n'),
};

function hono(body: string) {
  return ["import { Hono } from 'hono';", 'const app = new Hono();', `app.get('/greet', (c) => ${body});`].join('\n');
}

function svelteKit(body: string) {
  return [
    "import type { RequestEvent } from '@sveltejs/kit';",
    `export async function GET({ url }: RequestEvent) { ${body} }`,
  ].join('\n');
}

function nest(decorators: string, parameters: string, body: string) {
  return [
    "import { Controller, Get, Header, Next, Query, Render, Res } from '@nestjs/common';",
    "@Controller('greet')",
    'export class GreetController {',
    `  ${decorators}`,
    `  greet(${parameters}) { ${body} }`,
    '}',
  ].join('\n');
}

test('Hono c.html with request data in markup is reported by default', () => {
  const findings = findingsOf(ruleId, hono("c.html(`<h1>Hello ${c.req.query('name')}</h1>`)"));
  assert.equal(findings.length, 1);
  assert.ok(isDefault(findings[0]));
  assert.match(findings[0].message, /^`c\.req\.query\('name'\)` is placed into an HTML response/);
});

test('Hono c.html with the html tagged template or c.text stays quiet', () => {
  const escaped = hono("c.html(html`<h1>Hello ${c.req.query('name')}</h1>`)").replace(
    "import { Hono } from 'hono';",
    "import { Hono } from 'hono';\nimport { html } from 'hono/html';",
  );
  assert.deepEqual(findingsOf(ruleId, escaped), []);
  assert.deepEqual(findingsOf(ruleId, hono("c.text(`<h1>Hello ${c.req.query('name')}</h1>`)")), []);
});

test('a Web Response declared as text/html reports request data in its markup', () => {
  const body =
    "return new Response(`<p>${url.searchParams.get('q')}</p>`, { headers: { 'Content-Type': 'text/html; charset=utf-8' } });";
  const findings = findingsOf(ruleId, svelteKit(body));
  assert.equal(findings.length, 1);
  assert.ok(isDefault(findings[0]));
});

test('a Web Response without an HTML content type stays quiet', () => {
  for (const body of [
    "return new Response(`<p>${url.searchParams.get('q')}</p>`, { headers: { 'Content-Type': 'text/plain' } });",
    "return new Response(`<p>${url.searchParams.get('q')}</p>`);",
  ])
    assert.deepEqual(findingsOf(ruleId, svelteKit(body)), [], body);
});

test('h3 send with text/html reports by default; a returned markup string is contextual', () => {
  const sent = [
    "import { defineEventHandler, getQuery, send } from 'h3';",
    "export default defineEventHandler((event) => send(event, `<p>${getQuery(event).name}</p>`, 'text/html'));",
  ].join('\n');
  const sentFindings = findingsOf(ruleId, sent);
  assert.equal(sentFindings.length, 1);
  assert.ok(isDefault(sentFindings[0]));

  const returned = [
    "import { defineEventHandler, getQuery } from 'h3';",
    'export default defineEventHandler((event) => `<p>${getQuery(event).name}</p>`);',
  ].join('\n');
  const returnedFindings = findingsOf(ruleId, returned);
  assert.equal(returnedFindings.length, 1);
  assert.ok(returnedFindings[0].contextualReason);
});

test('an h3 handler that sets a header or returns an object stays quiet', () => {
  for (const handler of [
    "(event) => { setResponseHeader(event, 'Content-Type', 'text/plain'); return `<p>${getQuery(event).name}</p>`; }",
    '(event) => ({ html: `<p>${getQuery(event).name}</p>` })',
    "(event) => { setResponseHeader(event, 'Content-Type', 'text/x-display~test'); return `<p>${getQuery(event).name}</p>`; }",
  ]) {
    const source = [
      "import { defineEventHandler, getQuery, setResponseHeader } from 'h3';",
      `export default defineEventHandler(${handler});`,
    ].join('\n');
    assert.deepEqual(findingsOf(ruleId, source), [], handler);
  }
});

test('a NestJS route with an HTML @Header reports a returned markup string by default', () => {
  const source = nest(
    "@Get() @Header('Content-Type', 'text/html')",
    "@Query('name') name: string",
    'return `<h1>Hello ${name}</h1>`;',
  );
  const findings = findingsOf(ruleId, source, nestStub);
  assert.equal(findings.length, 1);
  assert.ok(isDefault(findings[0]));
});

test('a NestJS route without @Header is contextual, and JSON, @Render or @Res routes stay quiet', () => {
  const plain = findingsOf(
    ruleId,
    nest('@Get()', "@Query('name') name: string", 'return `<h1>Hello ${name}</h1>`;'),
    nestStub,
  );
  assert.equal(plain.length, 1);
  assert.ok(plain[0].contextualReason);
  for (const [decorators, parameters] of [
    ["@Get() @Header('Content-Type', 'application/json')", "@Query('name') name: string"],
    ["@Get() @Render('greet')", "@Query('name') name: string"],
    ['@Get()', "@Query('name') name: string, @Res() response: unknown"],
  ]) {
    const source = nest(decorators, parameters, 'return `<h1>Hello ${name}</h1>`;');
    assert.deepEqual(findingsOf(ruleId, source, nestStub), [], decorators + parameters);
  }
});

test('an HTML-only sink reports a bare request value with no literal markup around it', () => {
  const findings = findingsOf(ruleId, hono("c.html(c.req.query('name'))"));
  assert.equal(findings.length, 1);
  assert.ok(isDefault(findings[0]));
});

test('a whole request object in an HTML sink is contextual, not default', () => {
  const source = [
    "import { defineEventHandler, getQuery, send } from 'h3';",
    "export default defineEventHandler((event) => send(event, `<pre>${getQuery(event)}</pre>`, 'text/html'));",
  ].join('\n');
  const findings = findingsOf(ruleId, source);
  assert.equal(findings.length, 1);
  assert.ok(findings[0].contextualReason);
});

test('an h3 handler that only reads headers, defines an uncalled header writer or is passed by name is checked', () => {
  for (const [module, handlers] of [
    [
      'h3',
      "defineEventHandler((event) => { const agent = getHeader(event, 'user-agent'); return `<p>${getQuery(event).name} ${agent}</p>`; })",
    ],
    [
      'h3',
      "defineEventHandler((event) => { const later = () => setResponseHeader(event, 'Content-Type', 'text/plain'); return `<p>${getQuery(event).name}</p>`; })",
    ],
    ['h3', 'defineEventHandler(render)'],
  ]) {
    const source = [
      `import { defineEventHandler, getHeader, getQuery, setResponseHeader } from '${module}';`,
      'function render(event: any) { return `<p>${getQuery(event).name}</p>`; }',
      `export default ${handlers};`,
    ].join('\n');
    const findings = findingsOf(ruleId, source);
    assert.equal(findings.length, 1, handlers);
    assert.ok(findings[0].contextualReason, handlers);
  }
});

test('a Web Response with tuple headers set to text/html is checked', () => {
  const body =
    "return new Response(`<p>${url.searchParams.get('q')}</p>`, { headers: [['content-type', 'text/html']] });";
  const html = findingsOf(ruleId, svelteKit(body));
  assert.equal(html.length, 1);
  assert.ok(isDefault(html[0]));
  const plain = body.replace("'text/html'", "'text/plain'");
  assert.deepEqual(findingsOf(ruleId, svelteKit(plain)), []);
});

test('a NestJS route with @Res passthrough or a computed content type is contextual', () => {
  for (const [decorators, parameters] of [
    ['@Get()', "@Query('name') name: string, @Res({ passthrough: true }) response: unknown"],
    ["@Get() @Header('Content-Type', contentType)", "@Query('name') name: string"],
  ]) {
    const source = nest(decorators, parameters, 'return `<h1>Hello ${name}</h1>`;').replace(
      "@Controller('greet')",
      "declare const contentType: string;\n@Controller('greet')",
    );
    const findings = findingsOf(ruleId, source, nestStub);
    assert.equal(findings.length, 1, decorators + parameters);
    assert.ok(findings[0].contextualReason, decorators + parameters);
  }
});

test('Nuxt h3 helpers imported from #imports are checked in a server route', () => {
  const fileName = 'server/api/greet.ts';
  const source = [
    "import { defineEventHandler, getQuery, send } from '#imports';",
    "export default defineEventHandler((event) => send(event, `<p>${getQuery(event).name}</p>`, 'text/html'));",
  ].join('\n');
  const findings = withProgram('', { [fileName]: source }, (program: ProgramAdapter) =>
    analyzeFile(program, sourceFileNamed(program, fileName)),
  ).filter((finding: LocatedFinding) => finding.ruleId === ruleId);
  assert.equal(findings.length, 1);
});

test('h3 return classification needs a definite non-HTML content type for the same event', () => {
  for (const [setup, expected] of [
    ["setResponseHeader(event, 'x-example', 'sample');", 1],
    ["setResponseHeader(event, 'Content-Type', 'text/html');", 1],
    ["if (enabled) setResponseHeader(event, 'Content-Type', 'text/plain');", 1],
    ["setResponseHeader(other, 'Content-Type', 'text/plain');", 1],
    ["setResponseHeader(event, 'Content-Type', 'text/plain');", 0],
  ] as const) {
    const source = [
      "import * as h3 from 'h3';",
      "import { getQuery, setResponseHeader } from 'h3';",
      'declare const enabled: boolean, other: unknown;',
      `export default h3.defineEventHandler((event) => { ${setup} return \`<p>\${getQuery(event).name}</p>\`; });`,
    ].join('\n');
    assert.equal(findingsOf(ruleId, source).length, expected, setup);
  }
});

test('h3 send is recognized through its namespace binding', () => {
  const source = [
    "import * as h3 from 'h3';",
    "import { defineEventHandler, getQuery } from 'h3';",
    "export default defineEventHandler((event) => h3.send(event, getQuery(event).label, 'text/html'));",
  ].join('\n');
  const found = findingsOf(ruleId, source);
  assert.equal(found.length, 1);
  assert.ok(isDefault(found[0]));
});

test('a Web Response uses the last exact object key and treats repeated tuple headers as contextual', () => {
  const body =
    "return new Response(url.searchParams.get('q'), { headers: { 'Content-Type': 'text/html', 'Content-Type': 'text/plain' } });";
  assert.deepEqual(findingsOf(ruleId, svelteKit(body)), []);
  const reversedBody =
    "return new Response(url.searchParams.get('q'), { headers: { 'Content-Type': 'text/plain', 'Content-Type': 'text/html' } });";
  const reversed = findingsOf(ruleId, svelteKit(reversedBody));
  assert.equal(reversed.length, 1);
  assert.ok(isDefault(reversed[0]));
  const tuple =
    "return new Response(`<p>${url.searchParams.get('q')}</p>`, { headers: [['Content-Type', 'text/html'], ['content-type', 'text/plain']] });";
  const found = findingsOf(ruleId, svelteKit(tuple));
  assert.equal(found.length, 1);
  assert.ok(found[0].contextualReason);
});

test('a Web Response with repeated content types that include an unknown value is contextual', () => {
  for (const headers of [
    "{ 'Content-Type': 'text/plain', 'content-type': responseType }",
    "[['Content-Type', 'text/plain'], ['content-type', responseType]]",
    "{ ...{ 'Content-Type': 'text/plain' }, 'content-type': responseType }",
    "[...[['Content-Type', 'text/plain']], ['content-type', responseType]]",
  ]) {
    const body = [
      "const responseType = String(url.searchParams.get('type'));",
      "return new Response(`<p>${url.searchParams.get('q')}</p>`, { headers: " + headers + ' });',
    ].join('\n');
    const findings = findingsOf(ruleId, svelteKit(body));
    assert.equal(findings.length, 1, headers);
    assert.ok(findings[0].contextualReason, headers);
  }
});

test('a Web Response reads inline header spreads and preserves exact-key overrides', () => {
  for (const headers of [
    "{ ...{ ...{ 'Content-Type': 'text/html' } } }",
    "[...[...[['Content-Type', 'text/html']]]]",
  ]) {
    const body = "return new Response(url.searchParams.get('q'), { headers: " + headers + ' });';
    const found = findingsOf(ruleId, svelteKit(body));
    assert.equal(found.length, 1, headers);
    assert.ok(isDefault(found[0]), headers);
  }
  const overridden =
    "return new Response(url.searchParams.get('q'), { headers: { ...{ 'Content-Type': 'text/html' }, 'Content-Type': 'text/plain' } });";
  assert.deepEqual(findingsOf(ruleId, svelteKit(overridden)), []);
  const opaque =
    "const extra = Object.create(null); return new Response(`<p>${url.searchParams.get('q')}</p>`, { headers: { ...extra } });";
  assert.deepEqual(findingsOf(ruleId, svelteKit(opaque)), []);
});

test('a quoted passthrough in immutable Nest options allows the return response', () => {
  const source = nest(
    "@Get() @Header('Content-Type', 'text/html')",
    "@Query('name') name: string, @Res(responseOptions) response: unknown",
    'return name;',
  ).replace("@Controller('greet')", "const responseOptions = { ...{ 'passthrough': true } };\n@Controller('greet')");
  const found = findingsOf(ruleId, source, nestStub);
  assert.equal(found.length, 1);
  assert.ok(isDefault(found[0]));
});

test('a typed Nest string return stays contextual without a declared content type', () => {
  const found = findingsOf(ruleId, nest('@Get()', "@Query('name') name: string", 'return name;'), nestStub);
  assert.equal(found.length, 1);
  assert.ok(found[0].contextualReason);
});

test('an unknown Hono tag only provides contextual response evidence', () => {
  const source = hono("c.html(render`<p>${c.req.query('name')}</p>`)").replace(
    "import { Hono } from 'hono';",
    "import { Hono } from 'hono';\ndeclare const render: (parts: TemplateStringsArray, ...values: unknown[]) => string;",
  );
  const found = findingsOf(ruleId, source);
  assert.equal(found.length, 1);
  assert.ok(found[0].contextualReason);
});

test('a Nest Next parameter affects response classification only when referenced', () => {
  const args = "@Query('name') name: string, @Next() continueRoute: () => void";
  const found = findingsOf(ruleId, nest('@Get()', args, 'return name;'), nestStub);
  assert.equal(found.length, 1);
  assert.ok(found[0].contextualReason);
  assert.deepEqual(findingsOf(ruleId, nest('@Get()', args, 'continueRoute(); return name;'), nestStub), []);
});

test('a typed h3 bare string return is contextual without an explicit content type', () => {
  const source = [
    "import { defineEventHandler, getQuery } from 'h3';",
    'export default defineEventHandler((event) => { const label: string = getQuery(event).label; return label; });',
  ].join('\n');
  const found = findingsOf(ruleId, source);
  assert.equal(found.length, 1);
  assert.ok(found[0].contextualReason);
});

test('a named Hono handler gains response evidence only through a proven local app', () => {
  for (const [binding, callback, expected] of [
    ["import { Hono } from 'hono';", "function render(c) { return c.html(c.req.query('label')); }", 1],
    ["import { Hono } from 'hono';", "const render = (c) => c.html(c.req.query('label'));", 1],
    ["import { Hono } from 'another-package';", "function render(c) { return c.html(c.req.query('label')); }", 0],
    [
      "import { Hono } from 'hono';",
      "function render(c) { return c.html(c.req.query('label')); } render = () => 'static';",
      0,
    ],
  ] as const) {
    const source = [binding, 'const app = new Hono();', callback, "app.get('/card', render);"].join('\n');
    const found = findingsOf(ruleId, source);
    assert.equal(found.length, expected, source);
    if (found[0]) assert.ok(isDefault(found[0]));
  }
});

test('the named Hono request model is scoped to the reflected response trace', () => {
  const source = [
    "import { Hono } from 'hono';",
    'const app = new Hono();',
    "function render(c) { const label = c.req.query('label'); return c.html(label); }",
    "app.get('/card', render);",
  ].join('\n');
  withProgram(source, {}, (program, file) => {
    const handler = file.statements.find(ts.isFunctionDeclaration);
    const statement = handler?.body?.statements[0];
    assert.ok(statement && ts.isVariableStatement(statement));
    const sourceRead = statement.declarationList.declarations[0]?.initializer;
    assert.ok(sourceRead);
    const taint = createTaint(program);
    assert.equal(taint.trace(sourceRead, 'html'), undefined);
    assert.equal(analyzeFile(program, file).filter((finding) => finding.ruleId === ruleId).length, 1);
    assert.equal(taint.trace(sourceRead, 'html'), undefined);
  });
});

test('Nest passthrough remains contextual when a constant options object escapes', () => {
  const source = nest(
    "@Get() @Header('Content-Type', 'text/html')",
    "@Query('name') name: string, @Res(responseOptions) response: unknown",
    'return name;',
  ).replace(
    "@Controller('greet')",
    "const responseOptions = { passthrough: true };\nresponseOptions.passthrough = false;\n@Controller('greet')",
  );
  const found = findingsOf(ruleId, source, nestStub);
  assert.equal(found.length, 1);
  assert.ok(found[0].contextualReason);
});
