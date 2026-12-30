import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import { exampleFor } from '../../lib/editor/accessibility-examples.js';
import { knownRules } from '../../lib/shared/rules/accessibility/rule-ids.js';

test('every accessibility rule has a before and after example in JSX and in HTML', () => {
  for (const ruleId of knownRules) {
    for (const languageId of [
      'typescriptreact',
      'javascriptreact',
      'html',
      'vue',
      'svelte',
      'angular',
      'angular-html',
    ]) {
      const example = exampleFor(ruleId, languageId);
      assert.ok(example?.before && example.code && example.note, `${ruleId} has no ${languageId} example`);
      assert.notEqual(example.before, example.code, ruleId);
    }
  }
});

test('each JSX example parses on its own before and after the change', () => {
  for (const ruleId of knownRules) {
    const example = exampleFor(ruleId, 'typescriptreact');
    assert.ok(example?.before, ruleId);
    for (const markup of [example.before, example.code]) {
      const source = ts.createSourceFile('snippet.tsx', markup, ts.ScriptTarget.Latest, true, ts.ScriptKind.TSX);
      assert.deepEqual(source.parseDiagnostics, [], ruleId);
    }
  }
});

test('accessibility examples are not offered for other languages or rules', () => {
  assert.equal(exampleFor('a11y-img-missing-alt', 'python'), undefined);
  assert.equal(exampleFor('swallowed-error', 'html'), undefined);
});
