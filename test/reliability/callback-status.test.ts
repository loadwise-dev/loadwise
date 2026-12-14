import assert from 'node:assert/strict';
import test from 'node:test';
import ts from 'typescript';
import { returnsStatus } from '../../lib/reliability/callback-status.js';
import { withProgram } from '../performance/helpers.js';

test('optional chaining does not guard a nullable field on a union member', () => {
  const safe = (field: string) =>
    withProgram(
      `
    type State = { detail: { value: number } } | { detail: ${field} };
    function status(state?: State) { return { value: state?.detail.value }; }
  `,
      {},
      (program, source) => {
        const owner = source.statements.find(ts.isFunctionDeclaration);
        assert.ok(owner?.body);
        return returnsStatus(owner.body, program.getTypeChecker());
      },
    );
  assert.equal(safe('{ value: string } | undefined'), false);
  assert.equal(safe('{ value: string }'), true);
});
