import { test } from 'node:test';
import assert from 'node:assert/strict';
import { findingsOf } from './exposure-helpers.js';
import { stubs } from './helpers.js';

const xssRule = 'reflected-xss-response';
const xmlRule = 'xml-external-entities';
const route = (body: string) =>
  `import express from 'express';\ndeclare function escapeHtml(value: string): string;\nconst app = express();\napp.get('/greet', (req, res) => { ${body} });`;

test('request data inside an HTML string sent back is reported, as contextual only', () => {
  const bodies = [
    'res.send(`<h1>Hello ${req.query.name}</h1>`);',
    "res.send('<h1>Hello ' + req.query.name + '</h1>');",
    'const name = req.query.name; res.send(`<p>${name}</p>`);',
    'const message = `<p>Hello ${req.query.name}</p>`; res.send(message);',
    "const tag = '<p>'; const message = tag + req.query.name + '</p>'; res.send(message);",
  ];
  for (const body of bodies) {
    const findings = findingsOf(xssRule, route(body), stubs.express);
    assert.equal(findings.length, 1, body);
    assert.ok(findings[0].contextualReason, body);
    assert.match(findings[0].message, /^`req\.query\.name` is placed into an HTML response/);
  }
});

test('immutable local HTML bindings are also traced for Koa response bodies', () => {
  const source =
    "declare const app: { use(fn: (ctx: { query: { name: string }; body: unknown }) => void): void };\napp.use((ctx) => {\n  const message = '<p>Hello ' + ctx.query.name + '</p>';\n  ctx.body = message;\n});";
  const findings = findingsOf(xssRule, source);
  assert.equal(findings.length, 1);
  assert.ok(findings[0].contextualReason);
  assert.equal(findings[0].line, 3);
  assert.equal(findings[0].column, 33);
  assert.match(findings[0].message, /^`ctx\.query\.name` is placed into an HTML response/);
});

test('explicit HTML on the Express response reports direct request fields by default', () => {
  for (const [body, column] of [
    ["res.type('html').send('<p>' + req.query.name + '</p>');", 65],
    ["res.set('Content-Type', 'text/html; charset=utf-8'); res.end('<p>' + req.query.name + '</p>');", 104],
    ["const name = req.query.name; res.type('text').type('html').end('<p>' + name + '</p>');", 106],
    ["const unrelated = 'application/json'; res.status(200).type('html').send('<p>' + req.query.name + '</p>');", 115],
  ] as const) {
    const findings = findingsOf(xssRule, route(body), stubs.express);
    assert.equal(findings.length, 1, body);
    assert.equal(findings[0].contextualReason, undefined, body);
    assert.deepEqual([findings[0].line, findings[0].column], [4, column], body);
  }
});

test('response type evidence is ordered, receiver-specific and invalidated by unknown work', () => {
  for (const body of [
    "res.type('html').type('text/plain').send('<p>' + req.query.name + '</p>');",
    "res.set('content-type', 'application/json'); res.send('<p>' + req.query.name + '</p>');",
    "other.type('html'); res.end('<p>' + req.query.name + '</p>');",
    "res.type('html'); other.end('<p>' + req.query.name + '</p>');",
    "res.type('html'); configure(res); res.end('<p>' + req.query.name + '</p>');",
    "res.type('html').status(configure(res)).end('<p>' + req.query.name + '</p>');",
    "res.type('html'); res.set('content-type', selected); res.end('<p>' + req.query.name + '</p>');",
    "if (enabled) res.type('html'); res.end('<p>' + req.query.name + '</p>');",
    "res.end('<p>' + req.query.name + '</p>'); res.type('html');",
    "res = other; res.type('html').end('<p>' + req.query.name + '</p>');",
    "res.type('html').end('<p>' + escapeHtml(req.query.name) + '</p>');",
  ])
    assert.deepEqual(findingsOf(xssRule, route(body), stubs.express), [], body);
});

test('the explicit Express response status keeps bodyless responses quiet', () => {
  for (const body of [
    "res.status(204).type('html').end('<p>' + req.query.name + '</p>');",
    "res.status(304); res.type('html').send('<p>' + req.query.name + '</p>');",
    "res.status(103).type('html').end('<p>' + req.query.name + '</p>');",
    "res.type('html').status(205).send('<p>' + req.query.name + '</p>');",
  ])
    assert.deepEqual(findingsOf(xssRule, route(body), stubs.express), [], body);

  for (const [body, column] of [
    ["res.status(204).status(200).type('html').end('<p>' + req.query.name + '</p>');", 88],
    ["res.status(204); res.status(200).type('html').send('<p>' + req.query.name + '</p>');", 94],
    ["res.status(205).type('html').end('<p>' + req.query.name + '</p>');", 76],
    ["res.status(204).type('html').send('<p>' + req.query.name + '</p>', 200);", 77],
  ] as const) {
    const [finding] = findingsOf(xssRule, route(body), stubs.express);
    assert.ok(finding, body);
    assert.equal(finding.contextualReason, undefined, body);
    assert.deepEqual([finding.line, finding.column], [4, column], body);
  }
});

test('response state in sink arguments cannot prove the earlier HTML type or status', () => {
  for (const body of [
    "res.type('html').end('<p>' + req.query.name + (res.type('text/plain'), '') + '</p>');",
    "res.type('html'); res.end('<p>' + req.query.name + (configure(res), '') + '</p>');",
    "const output = res; res.type('html').end('<p>' + req.query.name + (output.type('text/plain'), '') + '</p>');",
  ])
    assert.deepEqual(findingsOf(xssRule, route(body), stubs.express), [], body);

  const body = "res.status(204).type('html').send('<p>' + req.query.name + (res.status(200), '') + '</p>');";
  const findings = findingsOf(xssRule, route(body), stubs.express);
  assert.equal(findings.length, 1);
  assert.ok(findings[0].contextualReason);
  assert.deepEqual([findings[0].line, findings[0].column], [4, 77]);
});

test('reading the Express status code preserves the earlier response evidence', () => {
  for (const body of [
    "res.type('text/plain').send('<p>' + req.query.name + res.statusCode + '</p>');",
    "res.type('text/plain').send('<p>' + req.query.name + (res).statusCode + '</p>');",
    "res.type('text/plain').send('<p>' + req.query.name + ((res))['statusCode'] + '</p>');",
    "const output = res; res.type('text/plain').send('<p>' + req.query.name + output['statusCode'] + '</p>');",
    "res.status(204).type('html').send('<p>' + req.query.name + res.statusCode + '</p>');",
  ])
    assert.deepEqual(findingsOf(xssRule, route(body), stubs.express), [], body);

  for (const body of [
    "res.status(204).type('html').send('<p>' + req.query.name + ((res.statusCode) = 200) + '</p>');",
    "res.status(204).type('html').send('<p>' + req.query.name + (((res).statusCode) = 200) + '</p>');",
    "res.status(204).type('html').send('<p>' + req.query.name + (delete (res).statusCode, '') + '</p>');",
  ]) {
    const [finding] = findingsOf(xssRule, route(body), stubs.express);
    assert.ok(finding?.contextualReason, body);
    assert.deepEqual([finding.line, finding.column], [4, 77]);
  }
});

test('directly called local helpers can change their captured response', () => {
  for (const body of [
    "function format() { res.type('text/plain'); return ''; } res.type('html').end('<p>' + req.query.name + format() + '</p>');",
    "const format = () => (res.type('text/plain'), ''); res.type('html').end('<p>' + req.query.name + format() + '</p>');",
  ])
    assert.deepEqual(findingsOf(xssRule, route(body), stubs.express), [], body);

  const readOnly =
    "const suffix = () => res.statusCode; res.type('text/plain').send('<p>' + req.query.name + suffix() + '</p>');";
  assert.deepEqual(findingsOf(xssRule, route(readOnly), stubs.express), []);
});

test('send retains contextual traces while end requires a direct request field', () => {
  const source = route("res.type('html').send('<p>' + req.query.name.trim() + '</p>');");
  const findings = findingsOf(xssRule, source, stubs.express);
  assert.equal(findings.length, 1);
  assert.ok(findings[0].contextualReason);
  const transformed = route("res.type('html').end('<p>' + req.query.name.trim() + '</p>');");
  assert.deepEqual(findingsOf(xssRule, transformed, stubs.express), []);
  const indirect = route("const name = req.query.name.trim(); res.type('html').end('<p>' + name + '</p>');");
  assert.deepEqual(findingsOf(xssRule, indirect, stubs.express), []);
  const mixed = route("res.type('html').send('<p>' + req.query.name.trim() + req.query.other + '</p>');");
  const direct = findingsOf(xssRule, mixed, stubs.express);
  assert.equal(direct.length, 1);
  assert.equal(direct[0].contextualReason, undefined);
  assert.deepEqual([direct[0].line, direct[0].column], [4, 89]);
});

test('an imported Express response parameter is recognized in a standalone handler', () => {
  const source =
    "import type { Request, Response as Reply } from 'express'; " +
    "export function greet(input: Request, output: Reply) { output.type('html').end('<p>' + input.query.name + '</p>'); }";
  const findings = findingsOf(xssRule, source, stubs.express);
  assert.equal(findings.length, 1);
  assert.equal(findings[0].contextualReason, undefined);
  assert.deepEqual([findings[0].line, findings[0].column], [1, 147]);
});

test('escaped values, JSON, plain text and server data are clean', () => {
  const bodies = [
    'res.send(`<h1>Hello ${escapeHtml(req.query.name)}</h1>`);',
    'const message = `<p>Hello ${escapeHtml(req.query.name)}</p>`; res.send(message);',
    'const message = `<h1>${req.query.name}</h1>`; res.json({ html: message });',
    "const message = `<${req.query.name}>`; res.type('json').send(message);",
    'const message = `Hello ${req.query.name}`; res.send(message);',
    'const message = `<h1>Hello ${req.user.name}</h1>`; res.send(message);',
    'const message = "<h1>Hello</h1>"; res.send(message);',
    'res.json({ html: `<h1>${req.query.name}</h1>` });',
    "res.type('json').send(`<${req.query.name}>`);",
    'res.send(`Hello ${req.query.name}`);',
    'res.send(`<h1>Hello ${req.user.name}</h1>`);',
    'res.send("<h1>Hello</h1>");',
  ];
  for (const body of bodies) assert.equal(findingsOf(xssRule, route(body), stubs.express).length, 0, body);
});

const libxmlStub = {
  'node_modules/libxmljs/index.d.ts':
    'export declare function parseXml(xml: string, options?: object): object;\nexport declare function parseXmlString(xml: string, options?: object): object;',
};

test('libxmljs options that load external entities are reported', () => {
  const bodies = [
    "import { parseXml } from 'libxmljs';\ndeclare const xml: string;\nparseXml(xml, { noent: true });",
    "import * as libxml from 'libxmljs';\ndeclare const xml: string;\nlibxml.parseXmlString(xml, { dtdload: true, nonet: true });",
    "import libxml from 'libxmljs2';\ndeclare const xml: string;\nlibxml.parseXml(xml, { noent: true, dtdload: true });",
  ];
  const counts = [1, 1, 1];
  bodies.forEach((source, index) => {
    assert.equal(findingsOf(xmlRule, source, libxmlStub).length, counts[index], source);
  });
});

test('default options, false values and other parsers are clean', () => {
  const bodies = [
    "import { parseXml } from 'libxmljs';\ndeclare const xml: string;\nparseXml(xml);",
    "import { parseXml } from 'libxmljs';\ndeclare const xml: string;\nparseXml(xml, { noent: false, nonet: true });",
    "import { parseXml } from 'libxmljs';\ndeclare const xml: string, flag: boolean;\nparseXml(xml, { noent: flag });",
    "declare function parseXml(xml: string, options: object): void;\nparseXml('', { noent: true });",
    "import { XMLParser } from 'fast-xml-parser';\nnew XMLParser({ processEntities: true });",
  ];
  for (const source of bodies) assert.equal(findingsOf(xmlRule, source, libxmlStub).length, 0, source);
});
