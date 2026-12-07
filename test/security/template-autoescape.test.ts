// template-autoescape-disabled for eta, ejs, express-handlebars, liquidjs and Mustache: the escaping
// switch turned off or the escape function replaced by an identity function, and the nearest safe
// configuration of each.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { findingsOf } from './exposure-helpers.js';
import type { LocatedFinding } from '../types/security.js';

const ruleId = 'template-autoescape-disabled';
const packages = {
  'node_modules/eta/index.d.ts': [
    'export declare class Eta {',
    '  constructor(options?: object);',
    '  configure(options: object): void;',
    '}',
  ].join('\n'),
  'node_modules/ejs/index.d.ts': [
    'export declare function render(template: string, data?: object, options?: object): string;',
    'export declare function compile(template: string, options?: object): (data: object) => string;',
  ].join('\n'),
  'node_modules/express-handlebars/index.d.ts': [
    'export declare function engine(config?: object): unknown;',
    'export declare function create(config?: object): unknown;',
    'declare function exphbs(config?: object): unknown;',
    'export default exphbs;',
  ].join('\n'),
  'node_modules/liquidjs/index.d.ts': 'export declare class Liquid { constructor(options?: object); }',
  'node_modules/mustache/index.d.ts':
    'declare const Mustache: { escape: (text: string) => string }; export default Mustache;',
};

// [line, 'D' default | 'C' contextual].
function ruleLines(source: string) {
  return findingsOf(ruleId, source, packages).map((finding: LocatedFinding) => [
    finding.line,
    finding.contextualReason ? 'C' : 'D',
  ]);
}

test('eta and express-handlebars with escaping turned off are reported; escaping left on is not', () => {
  const source = [
    "import { Eta } from 'eta';",
    "import exphbs, { engine, create } from 'express-handlebars';",
    'const eta = new Eta({ autoEscape: false });',
    'eta.configure({ autoEscape: false });',
    'engine({ compilerOptions: { noEscape: true } });',
    "create({ extname: '.hbs', compilerOptions: { noEscape: true } });",
    'exphbs({ compilerOptions: { noEscape: true } });',
    'const safe = new Eta({ autoEscape: true });',
    "safe.configure({ views: 'views' });",
    'engine({ compilerOptions: { noEscape: false } });',
    'engine({ compilerOptions: { noEscape: true, ...safeCompiler } });',
    'engine({ compilerOptions: { noEscape: true }, ...safeConfig });',
    "create({ extname: '.hbs' });",
    'declare const safeCompiler: object, safeConfig: object;',
  ].join('\n');
  assert.deepEqual(
    ruleLines(source),
    [3, 4, 5, 6, 7].map((line) => [line, 'D']),
  );
});

test('an identity escape function in ejs or Mustache is contextual; a real escaper is not reported', () => {
  const source = [
    "import * as ejs from 'ejs';",
    "import Mustache from 'mustache';",
    'declare const page: string, sanitize: (text: string) => string;',
    'ejs.render(page, {}, { escape: (text: string) => text });',
    'ejs.compile(page, { escapeFunction: function (text: string) { return text; } });',
    'Mustache.escape = (text) => text;',
    'ejs.render(page, {}, { escape: sanitize });',
    'ejs.compile(page, { escapeFunction: (text: string) => sanitize(text) });',
    'Mustache.escape = (text) => sanitize(text);',
    'const view = { escape: (text: string) => text };',
    'view.escape = (text) => text;',
  ].join('\n');
  assert.deepEqual(
    ruleLines(source),
    [4, 5, 6].map((line) => [line, 'C']),
  );
});

test('a liquidjs engine without outputEscape or with an identity one is contextual; one that escapes is not reported', () => {
  const source = [
    "import { Liquid } from 'liquidjs';",
    'declare const options: object;',
    'new Liquid();',
    "new Liquid({ root: 'views' });",
    "new Liquid({ root: 'views', outputEscape: 'escape' });",
    "new Liquid({ root: 'views', outputEscape: (value: string) => value });",
    "new Liquid({ root: 'views', outputEscape: (value: string) => encodeURIComponent(value) });",
    'new Liquid(options);',
    "new Liquid({ ...options, root: 'views' });",
  ].join('\n');
  assert.deepEqual(ruleLines(source), [
    [3, 'C'],
    [4, 'C'],
    [6, 'C'],
  ]);
});
