import assert from 'node:assert/strict';
import fs from 'node:fs';
import test from 'node:test';
import ts from 'typescript';
import { check } from '../../../lib/performance/query-loops/guard-queries.js';
import { createRuleContext, withProgram } from '../helpers.js';
import type { CallExpression, Node, SourceFile } from 'typescript';

const guard = `interface CanActivate { canActivate(): unknown }
declare const sessions: { find(): unknown };
class SessionGuard implements CanActivate { canActivate() { return sessions.find(); } }`;

function guardCall(sourceFile: SourceFile): CallExpression {
  let found: CallExpression | undefined;
  (function visit(node: Node): void {
    if (ts.isCallExpression(node)) found = node;
    else ts.forEachChild(node, visit);
  })(sourceFile);
  assert.ok(found);
  return found;
}

test('a guard call that is no database query does not scan the project for registrations', (context) => {
  withProgram(guard, {}, (program, sourceFile) => {
    const directories = context.mock.method(fs, 'readdirSync', () => []);
    const reports: string[] = [];
    const queryContext = createRuleContext(program, {
      report: (_node, _rule, message) => reports.push(message),
    });
    check(guardCall(sourceFile), queryContext);
    assert.deepEqual(reports, []);
    assert.equal(directories.mock.callCount(), 0);
  });
});
