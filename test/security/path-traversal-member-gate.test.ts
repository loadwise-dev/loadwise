import { test } from 'node:test';
import assert from 'node:assert/strict';
import { lintBothWays, stubs } from './helpers.js';
import type { LocatedFinding } from '../types/security.js';

const ruleId = 'path-traversal';

const lookup = [
  'const loadKnown = async () => new Map([["a", 1]]);',
  'const retrieve = async (name: string) => {',
  '  const known = await loadKnown();',
  '  if (known.has(name)) return known.get(name) ?? null;',
  '  return null;',
  '};',
].join('\n');

function handler(body: string, preamble = lookup) {
  return [
    "import express from 'express';",
    "import fs from 'node:fs/promises';",
    preamble,
    'const app = express();',
    `app.post('/verdict', async (req, res) => { ${body} });`,
  ].join('\n');
}

function findings(source: string) {
  return lintBothWays(source, stubs.express).typed.filter((finding: LocatedFinding) => finding.ruleId === ruleId);
}

const sink = "await fs.readFile('./data/' + key + '.yml', 'utf8');";

// The helper's collection entries are not checked, so a gated path stays reported with a reason.
const gated = /lookup helper against a collection the request does not supply/;

function assertGated(source: string) {
  const reported = findings(source);
  assert.equal(reported.length, 1);
  assert.match(reported[0].contextualReason ?? '', gated);
}

function assertPlain(source: string) {
  const reported = findings(source);
  assert.equal(reported.length, 1);
  assert.equal(reported[0].contextualReason, undefined);
}

test('a path built from a key a registry lookup returned early on is reported with a reason', () => {
  const body = [
    'const key = req.body.key;',
    'let found;',
    'try {',
    '  found = await retrieve(key);',
    '  if (found == null) { res.status(404).end(); return; }',
    '} catch (error) {',
    '  res.status(500).end();',
    '  return;',
    '}',
    sink,
  ].join('\n');
  assertGated(handler(body));
});

test('a const result checked with a negation gates the path', () => {
  const body = ['const key = req.body.key;', 'const found = await retrieve(key);', 'if (!found) return;', sink].join(
    '\n',
  );
  assertGated(handler(body));
});

test('a lookup whose collection comes from the request keeps the finding', () => {
  const requestLookup = [
    'const retrieve = async (name: string, list: string[]) => {',
    '  const known = new Set(list);',
    '  if (known.has(name)) return name;',
    '  return null;',
    '};',
  ].join('\n');
  const body = [
    'const key = req.body.key;',
    'const found = await retrieve(key, req.body.list);',
    'if (found == null) return;',
    sink,
  ].join('\n');
  assertPlain(handler(body, requestLookup));
});

test('a caller that does not exit on a missing entry keeps the finding', () => {
  const body = ['const key = req.body.key;', 'const found = await retrieve(key);', 'res.json(found);', sink].join('\n');
  assertPlain(handler(body));
});

test('a caller that does not await the async lookup keeps the finding', () => {
  const body = ['const key = req.body.key;', 'const found = retrieve(key);', 'if (found == null) return;', sink].join(
    '\n',
  );
  assertPlain(handler(body));
});

test('a lookup keyed by a different variable than the path keeps the finding', () => {
  const body = [
    'const key = req.body.key;',
    'const other = req.body.other;',
    'const found = await retrieve(other);',
    'if (found == null) return;',
    sink,
  ].join('\n');
  assertPlain(handler(body));
});

test('a catch block that falls through keeps the finding', () => {
  const body = [
    'const key = req.body.key;',
    'let found;',
    'try {',
    '  found = await retrieve(key);',
    '  if (found == null) return;',
    '} catch (error) {',
    '  console.log(error);',
    '}',
    sink,
  ].join('\n');
  assertPlain(handler(body));
});

test('a lookup that returns a value for any key keeps the finding', () => {
  const anyKey = 'const retrieve = async (name: string) => { return name; };';
  const body = [
    'const key = req.body.key;',
    'const found = await retrieve(key);',
    'if (found == null) return;',
    sink,
  ].join('\n');
  assertPlain(handler(body, anyKey));
});

function lookupReasons(requestLookup: string, extraArgument = '') {
  const body = [
    'const key = req.body.key;',
    `const found = await retrieve(key${extraArgument});`,
    'if (found == null) return;',
    sink,
  ].join('\n');
  return findings(handler(body, requestLookup)).map((finding: LocatedFinding) => finding.contextualReason);
}

test('a lookup whose has() is not a built-in Set or Map keeps the finding', () => {
  const anyKnown = [
    'const retrieve = async (name: string) => {',
    '  const known = { has: Boolean };',
    '  if (known.has(name)) return name;',
    '  return null;',
    '};',
  ].join('\n');
  assert.deepEqual(lookupReasons(anyKnown), [undefined]);
});

test('a lookup that checks a transformed copy of its parameter keeps the finding', () => {
  const transformed = [
    'const retrieve = async (name: string) => {',
    "  const known = new Set(['a']);",
    "  name = name.split('/').pop()!;",
    '  if (known.has(name)) return name;',
    '  return null;',
    '};',
  ].join('\n');
  assert.deepEqual(lookupReasons(transformed), [undefined]);
});

test('a lookup whose collection comes from the request through an alias keeps the finding', () => {
  const aliased = [
    'const retrieve = async (name: string, list: string[]) => {',
    '  const entries = list;',
    '  const known = new Set(entries);',
    '  if (known.has(name)) return name;',
    '  return null;',
    '};',
  ].join('\n');
  assert.deepEqual(lookupReasons(aliased, ', req.body.list'), [undefined]);
});

test('a lookup filled from the request inside a callback keeps the finding', () => {
  const callbackFilled = [
    'const retrieve = async (name: string, list: string[]) => {',
    '  const known = new Set<string>();',
    '  list.forEach((value) => known.add(value));',
    '  if (known.has(name)) return name;',
    '  return null;',
    '};',
  ].join('\n');
  assert.deepEqual(lookupReasons(callbackFilled, ', req.body.list'), [undefined]);
});

test('a lookup that adds its parameter through an alias keeps the finding', () => {
  const aliasFilled = [
    'const retrieve = async (name: string) => {',
    "  const known = new Set(['a']);",
    '  const alias = known;',
    '  alias.add(name);',
    '  if (known.has(name)) return name;',
    '  return null;',
    '};',
  ].join('\n');
  assert.deepEqual(lookupReasons(aliasFilled), [undefined]);
});

test('a lookup in a fixed local Set gates the path with a reason', () => {
  const fixed = [
    'const retrieve = async (name: string) => {',
    "  const allowed = ['a', 'b'];",
    '  const known = new Set(allowed);',
    '  if (known.has(name)) return name;',
    '  return null;',
    '};',
  ].join('\n');
  const [reason, ...rest] = lookupReasons(fixed);
  assert.match(reason ?? '', gated);
  assert.deepEqual(rest, []);
});

test('a lookup built from a local list the parameter is pushed into keeps the finding', () => {
  const sourceFilled = [
    'const retrieve = async (name: string) => {',
    "  const allowed = ['a'];",
    '  allowed.push(name);',
    '  const known = new Set(allowed);',
    '  if (known.has(name)) return name;',
    '  return null;',
    '};',
  ].join('\n');
  assert.deepEqual(lookupReasons(sourceFilled), [undefined]);
});

test('a request property the lookup did not check keeps the finding plain', () => {
  const body = [
    'const key = req.body.key;',
    'const found = await retrieve(key);',
    'if (!found) return;',
    "await fs.readFile('./data/' + key + req.body.tail + '.yml');",
  ].join('\n');
  assertPlain(handler(body));
});

test('a lookup checked only inside a conditional branch keeps the finding plain', () => {
  const body = [
    'const key = req.body.key;',
    'if (req.body.check) {',
    '  let found;',
    '  try {',
    '    found = await retrieve(key);',
    '    if (found == null) return;',
    '  } catch {',
    '    return;',
    '  }',
    '}',
    sink,
  ].join('\n');
  assertPlain(handler(body));
});

test('a lookup in a collection holding a parent segment does not clear the finding', () => {
  const unsafeEntries = [
    'const retrieve = async (name: string) => {',
    "  const known = new Set(['../other']);",
    '  if (known.has(name)) return name;',
    '  return null;',
    '};',
  ].join('\n');
  assert.equal(lookupReasons(unsafeEntries).length, 1);
});
