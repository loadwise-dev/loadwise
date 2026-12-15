import assert from 'node:assert/strict';
import { test } from 'node:test';
import { MAX_YAML_ANCHOR_ALIAS_PAIRS, parseYamlOpenApi } from '../../lib/performance/contracts/openapi-yaml.js';

test('recursive aliases are rejected before expansion even when an earlier anchor shares their name', () => {
  for (const yaml of ['item: &item { child: *item }', 'old: &item {}\nitems: &item [*item]']) {
    assert.throws(() => parseYamlOpenApi(yaml), /Recursive YAML alias/);
  }
});

const sharedProperties = (count: number) =>
  Array.from({ length: count }, (_, index) => `    field${index}: {type: string}`).join('\n');
const aliasUses = (count: number) => Array.from({ length: count }, (_, index) => `use${index}: *shared`).join('\n');

test('refuses a document whose shared anchor expands to millions of nodes', () => {
  const document = `shared: &shared\n${sharedProperties(1000)}\n${aliasUses(2500)}\n`;
  assert.throws(() => parseYamlOpenApi(document), /expand to \d+ nodes/);
});

test('accepts a document that reuses a modest anchor many times', () => {
  const document = `shared: &shared\n${sharedProperties(10)}\n${aliasUses(2000)}\n`;
  assert.doesNotThrow(() => parseYamlOpenApi(document));
});

test('accepts small anchors nested one level inside another and each reused many times', () => {
  const failureUses = Array.from({ length: 120 }, (_, index) => `  f${index}: *failure`).join('\n');
  const errorsUses = Array.from({ length: 120 }, (_, index) => `  e${index}: *errors`).join('\n');
  const document = [
    'failure: &failure {description: error}',
    'errors: &errors {"500": *failure}',
    `direct:\n${failureUses}`,
    `nested:\n${errorsUses}`,
    '',
  ].join('\n');
  assert.doesNotThrow(() => parseYamlOpenApi(document));
});

test('refuses a document whose aliases expand exponentially', () => {
  const levels = ['l0: &l0 [0, 0, 0, 0, 0, 0, 0, 0, 0, 0]'];
  for (let level = 1; level <= 7; level += 1) {
    levels.push(`l${level}: &l${level} [${Array.from({ length: 10 }, () => `*l${level - 1}`).join(', ')}]`);
  }
  assert.throws(() => parseYamlOpenApi(`${levels.join('\n')}\n`), /expand to \d+ nodes/);
});

test('accepts one small anchor used on thousands of operations', () => {
  const operations = Array.from({ length: 3000 }, (_, index) => `  /items${index}:\n    "500": *failure`).join('\n');
  const document = `x-shared:\n  failure: &failure {description: error}\npaths:\n${operations}\n`;
  assert.doesNotThrow(() => parseYamlOpenApi(document));
});

test('refuses a document with more alias uses than the limit and names the limit', () => {
  const document = `shared: &shared {a: 1}\n${aliasUses(20_001)}\n`;
  assert.throws(() => parseYamlOpenApi(document), /20000 alias limit/);
});

test('refuses a document whose anchors times aliases exceed the limit before resolving them', () => {
  const aliasCount = 20_000;
  const anchorCount = Math.floor(MAX_YAML_ANCHOR_ALIAS_PAIRS / aliasCount) + 1;
  const anchors = Array.from({ length: anchorCount }, (_, index) => `  - &a${index} ${index}`).join('\n');
  const aliases = Array.from({ length: aliasCount }, (_, index) => `  - *a${index % anchorCount}`).join('\n');
  const document = `anchors:\n${anchors}\naliases:\n${aliases}\n`;
  assert.throws(() => parseYamlOpenApi(document), /anchor-times-alias limit/);
});

test('locates a path that continues through an alias', () => {
  const document = ['shared: &shared', '  inner:', '    leaf: 1', 'use: *shared', ''].join('\n');
  const { locate } = parseYamlOpenApi(document);
  assert.deepEqual(locate(['use', 'inner', 'leaf']), { line: 3, column: 5 });
});
