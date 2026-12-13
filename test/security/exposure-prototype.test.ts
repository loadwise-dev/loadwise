import { test } from 'node:test';
import assert from 'node:assert/strict';
import { findingsOf, defaultFindingsOf } from './exposure-helpers.js';
import { stubs } from './helpers.js';

const ruleId = 'prototype-pollution';
const route = (body: string, preamble = '') =>
  `import express from 'express';\n${preamble}\nconst app = express();\napp.post('/settings', (req, res) => { ${body} });`;

test('a nested write through a request-controlled key is reported', () => {
  const bodies = [
    'const target: any = {}; const [section, field] = Object.keys(req.body); target[section][field] = req.body[field];',
    'const target: any = {}; target[req.body.section].enabled = true;',
    'const target: any = {}; for (const key of Object.keys(req.body)) { target[key][req.body.field] = 1; }',
  ];
  for (const body of bodies) assert.equal(defaultFindingsOf(ruleId, route(body), stubs.express).length, 1, body);
});

test('a single-level write through a request key is contextual', () => {
  const findings = findingsOf(
    ruleId,
    route('const target: any = {}; target[req.body.key] = req.body.value;'),
    stubs.express,
  );
  assert.equal(findings.length, 1);
  assert.equal(findings[0].contextualReason, 'Sets one own key; pollution needs a nested write.');
});

test('lodash merge, defaultsDeep and path writes with request data are reported', () => {
  const bodies = [
    "import _ from 'lodash';\nconst settings: any = {}; _.merge(settings, req.body);",
    "import { merge } from 'lodash';\nconst settings: any = {}; merge({}, defaults, req.body);",
    "import defaultsDeep from 'lodash/defaultsDeep';\nconst settings: any = {}; defaultsDeep(settings, req.body);",
    "import { set } from 'lodash';\nconst settings: any = {}; set(settings, req.body.path, 1);",
    "import { mergeWith } from 'lodash';\nconst settings: any = {}; mergeWith(settings, req.body, customizer);",
  ];
  for (const body of bodies) {
    const [imports, statement] = body.split('\n');
    const source = `${imports}\ndeclare const defaults: object; declare const customizer: any;\n${route(statement)}`;
    assert.equal(defaultFindingsOf(ruleId, source, stubs.express).length, 1, body);
  }
});

test('lodash merge is contextual when the installed release skips prototype keys', () => {
  const source = route(
    'const settings: any = {}; merge(settings, req.body); set(settings, req.body.path, 1);',
    "import { merge, set } from 'lodash';",
  );
  const lodash = (version: string) => ({
    ...stubs.express,
    'node_modules/lodash/package.json': JSON.stringify({ name: 'lodash', version, types: 'index.d.ts' }),
    'node_modules/lodash/index.d.ts':
      'export declare function merge(...values: any[]): any;\nexport declare function set(...values: any[]): any;',
  });
  const commonJs = source.replace("import { merge, set } from 'lodash';", "const { merge, set } = require('lodash');");
  const required = findingsOf(ruleId, commonJs, lodash('4.17.21'));
  assert.equal(required.length, 2);
  for (const finding of required) assert.match(finding.contextualReason ?? '', /installed lodash 4\.17\.21 skips/);
  assert.equal(defaultFindingsOf(ruleId, commonJs, lodash('4.17.4')).length, 2);
  const fixed = findingsOf(ruleId, source, lodash('4.17.21'));
  assert.equal(fixed.length, 2);
  for (const finding of fixed) assert.match(finding.contextualReason ?? '', /installed lodash 4\.17\.21 skips/);
  assert.equal(defaultFindingsOf(ruleId, source, lodash('4.17.4')).length, 2);
});

test('a project-local recursive merge that does not guard its keys is reported', () => {
  const merge = [
    'function deepMerge(target: any, source: any) {',
    '  for (const key in source) {',
    "    if (typeof source[key] === 'object') { target[key] = deepMerge(target[key] ?? {}, source[key]); }",
    '    else target[key] = source[key];',
    '  }',
    '  return target;',
    '}',
  ].join('\n');
  assert.equal(defaultFindingsOf(ruleId, route('deepMerge({}, req.body);', merge), stubs.express).length, 1);
  for (const guard of [
    'if (!Object.prototype.hasOwnProperty.call(source, key)) continue;',
    "if (key === 'constructor') console.info('seen');",
    "if (key === 'prototype') continue;",
  ]) {
    const body = merge.replace('for (const key in source) {', 'for (const key in source) { ' + guard);
    assert.deepEqual(
      defaultFindingsOf(ruleId, route('deepMerge({}, req.body);', body), stubs.express).map(({ line }) => line),
      [10],
      guard,
    );
  }
  const allowed = merge.replace(
    'for (const key in source) {',
    "for (const key in source) { if (!['label', 'count'].includes(key)) continue;",
  );
  assert.equal(findingsOf(ruleId, route('deepMerge({}, req.body);', allowed), stubs.express).length, 0);
  const guarded = merge.replace(
    'for (const key in source) {',
    "for (const key in source) { if (key === '__proto__' || key === 'constructor' || key === 'prototype') continue;",
  );
  for (const body of [guarded, guarded.replace('const key in source', 'let key in source')])
    assert.equal(findingsOf(ruleId, route('deepMerge({}, req.body);', body), stubs.express).length, 0);
});

test('guarded keys, literal keys, safe targets, copies and non-request data are clean', () => {
  const bodies = [
    "const target: any = {}; const key = req.body.key; if (key === '__proto__' || key === 'constructor' || key === 'prototype') return; target[key][1] = 1;",
    'const target: any = {}; target.section[req.body.key] = 1; target["a"]["b"] = req.body.value;',
    'const target = Object.create(null); target[req.body.section][req.body.field] = 1;',
    'const target = new Map<string, any>(); target[req.body.section][req.body.field] = 1;',
    'const copy = { ...req.body }; const merged = Object.assign({}, defaults, req.body);',
    'const target: any = {}; target[config.section][config.field] = 1;',
    'import_.merge(settings, defaults);',
    'merge(settings, req.body);',
    'unrelated(settings, req.body);',
  ];
  for (const body of bodies) {
    const source = route(
      body,
      'declare const defaults: object; declare const config: any; declare const settings: any; declare const import_: any; declare function merge(a: object, b: object): void; declare function unrelated(a: object, b: object): void;',
    );
    assert.equal(defaultFindingsOf(ruleId, source, stubs.express).length, 0, body);
  }
  const lodashWithoutRequest =
    "import { merge } from 'lodash';\ndeclare const a: object; declare const b: object;\nmerge(a, b);";
  assert.equal(findingsOf(ruleId, lodashWithoutRequest).length, 0);
});

test('a const Set of blocked keys guards a write only when it lists __proto__ and constructor and is never changed', () => {
  const write = 'const key = req.params.key; if (BLOCKED.has(key)) return; settings[key] = req.body.value;';
  const preamble = (keys: string) => `const settings = {};\nconst BLOCKED = new Set([${keys}]);`;
  const complete = "'__proto__', 'constructor', 'prototype'";
  assert.equal(findingsOf(ruleId, route(write, preamble(complete)), stubs.express).length, 0);
  assert.equal(findingsOf(ruleId, route(write, preamble("'__proto__', 'constructor'")), stubs.express).length, 0);
  for (const unsafe of [
    preamble("'__proto__', 'prototype'"),
    `${preamble(complete)}\nBLOCKED.delete('constructor');`,
    `const settings: any = {};\nlet BLOCKED = new Set([${complete}]);`,
    `${preamble(complete)}\nconst alias = BLOCKED; alias.delete('constructor');`,
    `${preamble(complete)}\nBLOCKED['delete']('constructor');`,
    `${preamble(complete)}\ndeclare function configure(keys: Set<string>): void; configure(BLOCKED);`,
    `const settings: any = {};\nexport const BLOCKED = new Set([${complete}]);`,
  ])
    assert.equal(findingsOf(ruleId, route(write, unsafe), stubs.express).length, 1, unsafe);
});

test('a __proto__ and constructor guard is enough unless the indexed object is a function', () => {
  const guard = "if (key === '__proto__' || key === 'constructor') continue;";
  const loop = (target: string, check: string) =>
    `for (const key of Object.keys(req.body)) { ${check} ${target}[key] = { ...req.body[key] }; }`;
  const preamble =
    'const target = {};\ndeclare const dynamic: any; declare const unknownTarget: unknown; declare const handlers: { (): void; [key: string]: any };';
  const count = (body: string) => findingsOf(ruleId, route(body, preamble), stubs.express).length;
  assert.equal(count(loop('target', guard)), 0);
  assert.equal(count(loop('target', "if (key === '__proto__') continue;")), 1);
  assert.equal(count(loop('handlers', guard)), 1);
  assert.equal(count(loop('dynamic', guard)), 1);
  assert.equal(count(loop('unknownTarget', guard)), 1);
});

test('a defaulting write of the same slot in a recursive merge is clean; the leaf write and the call stay', () => {
  const merge = [
    'function merge(target: any, source: any) {',
    '  for (const key of Object.keys(source)) {',
    "    if (typeof source[key] === 'object') {",
    '      target[key] = target[key] ?? {};',
    '      merge(target[key], source[key]);',
    '    } else target[key] = source[key];',
    '  }',
    '}',
  ].join('\n');
  const lines = (body: string) =>
    findingsOf(ruleId, route('merge({}, req.body);', body), stubs.express).map(({ line }) => line);
  assert.deepEqual(lines(merge), [7, 11]);
  assert.deepEqual(lines(merge.replace('target[key] ?? {}', 'target[key] ?? source[key]')), [5, 7, 11]);
});

test('a walked parameter key path remains contextual after a partial key check', () => {
  const walker = (guard: string) =>
    [
      'function setKey(target: any, keyPath: string[], value: unknown) {',
      '  let current = target;',
      '  for (let index = 0; index < keyPath.length - 1; index++) { current = current[keyPath[index]]; }',
      `  ${guard}current[keyPath[keyPath.length - 1]] = value;`,
      '}',
    ].join('\n');
  const [finding] = findingsOf(ruleId, walker(''), stubs.express);
  assert.match(finding.contextualReason ?? '', /key path is a function parameter/);
  assert.equal(findingsOf(ruleId, walker("if (keyPath.includes('__proto__')) return; "), stubs.express).length, 1);
  const checked = walker('').replace(
    'let current = target;',
    "if (keyPath.includes('__proto__') || keyPath.includes('constructor') || keyPath.includes('prototype')) return; let current = target;",
  );
  assert.equal(findingsOf(ruleId, checked, stubs.express).length, 0);
  const mutated = checked.replace('let current = target;', "keyPath.push('blue'); let current = target;");
  assert.equal(findingsOf(ruleId, mutated, stubs.express).length, 0);
  assert.equal(findingsOf(ruleId, mutated.replace("'blue'", 'String(value)'), stubs.express).length, 1);
  const fixedTarget = 'function set(keyPath: string[]) { const target: any = {}; target[keyPath[0]] = 1; }';
  assert.equal(findingsOf(ruleId, fixedTarget, stubs.express).length, 0);
});
