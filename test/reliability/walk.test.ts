import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import type { Node } from 'typescript';
import { walkNodes, withSharedWalk } from '../../lib/reliability/walk.js';

test('shared walks retain source order and independent early exits and subtree skips', () => {
  const source = ts.createSourceFile(
    'main.ts',
    'first(); function nested() { second(); } last();',
    ts.ScriptTarget.Latest,
    true,
  );
  const calls = (stopAt?: string, skipChildren?: (node: Node) => boolean) => {
    const names: string[] = [];
    walkNodes(
      source,
      (node) => {
        if (!ts.isCallExpression(node)) return;
        const name = node.expression.getText();
        names.push(name);
        return name === stopAt;
      },
      skipChildren,
    );
    return names;
  };
  const expected = ['first', 'second', 'last'];
  assert.deepEqual(calls(), expected);
  withSharedWalk(source, () => {
    assert.deepEqual(calls('first'), ['first']);
    assert.deepEqual(calls(undefined, ts.isFunctionLike), ['first', 'last']);
    assert.deepEqual(calls(), expected);
  });
  assert.deepEqual(calls(), expected);
});
