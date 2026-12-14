import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import { singleLine } from '../../lib/maintainability/site-fixes/helpers.js';

function compact(text: string) {
  const source = ts.createSourceFile('sample.ts', text, ts.ScriptTarget.Latest, true);
  return singleLine(text, source.statements[0]);
}

test('joining a condition removes trailing commas but preserves array holes and inline spacing', () => {
  const input = 'matches(\n  [1,,\n  ],\n  {\n    count:  2,\n  },\n)';
  for (const newline of ['\n', '\r\n']) {
    assert.equal(compact(input.replaceAll('\n', newline)), 'matches([1,, ], { count:  2 })');
  }
});

test('joining a condition retains a final omitted array element even after whitespace', () => {
  for (const input of ['[,\n]', '[1, ,\n]', '[1,\n  ,\n]', '[1,\r\n  ,\r\n]']) {
    const joined = compact(input);
    assert.ok(joined);
    assert.doesNotMatch(joined, /[\r\n]/);
    assert.equal(joined.replaceAll(/\s/g, ''), input.replaceAll(/\s/g, ''));
  }
});

test('joining a condition keeps comments and multiline literals out of generated rewrites', () => {
  assert.equal(compact('matches(\n  // preserve this\n  value\n)'), undefined);
  assert.equal(compact('matches(\n  `two\nlines`\n)'), undefined);
});

test('joining a condition preserves automatic semicolons in nested callbacks', () => {
  assert.equal(compact('items.some(item => {\n  record(item)\n  return item.ok\n})'), undefined);
  assert.equal(compact('items.some(item => {\n  return\n  item.ok;\n})'), undefined);
  assert.equal(
    compact('items.some(item => {\n  record(item);\n  return item.ok;\n})'),
    'items.some(item => { record(item); return item.ok; })',
  );
});
