import { ts } from '../engine/compiler.js';
import { stringValue } from '../schema/ts-helpers.js';
import type { CallExpression, Expression, Node } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const idempotencyKeyHeader = 'idempotency-key';

function memberReceiver(expression: Expression, name: string): Expression | undefined {
  const value = ts.skipOuterExpressions(expression);
  if (ts.isPropertyAccessExpression(value) && !value.questionDotToken && value.name.text === name) {
    return ts.skipOuterExpressions(value.expression);
  }
}

function adjacentRegistration(call: CallExpression): CallExpression | undefined {
  const expression = ts.isAwaitExpression(call.parent) ? call.parent : call;
  const statement = expression.parent;
  if (!ts.isExpressionStatement(statement)) return;
  const owner = statement.parent;
  if (!ts.isSourceFile(owner) && !ts.isBlock(owner)) return;
  const previous = owner.statements[owner.statements.indexOf(statement) - 1];
  if (!previous || !ts.isExpressionStatement(previous)) return;
  const registration = ts.skipOuterExpressions(previous.expression);
  return ts.isCallExpression(registration) && !registration.questionDotToken ? registration : undefined;
}

function sameIdentifier(left: Node, right: Node, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(left) || !ts.isIdentifier(right)) return false;
  const symbol = checker.getSymbolAtLocation(left);
  return symbol !== undefined && symbol === checker.getSymbolAtLocation(right);
}

function deletesKeyAndReturnsConfig(callback: Expression, checker: CheckerAdapter): boolean {
  const handler = ts.skipOuterExpressions(callback);
  if (!ts.isArrowFunction(handler) && !ts.isFunctionExpression(handler)) return false;
  if (handler.parameters.length !== 1 || !ts.isBlock(handler.body) || handler.body.statements.length !== 2)
    return false;
  const config = handler.parameters[0].name;
  const [first, last] = handler.body.statements;
  if (!ts.isReturnStatement(last) || !last.expression || !sameIdentifier(config, last.expression, checker))
    return false;
  if (!ts.isExpressionStatement(first) || !ts.isCallExpression(first.expression)) return false;
  const deletion = first.expression;
  const headers = memberReceiver(deletion.expression, 'delete');
  const receiver = headers && memberReceiver(headers, 'headers');
  return (
    receiver !== undefined &&
    sameIdentifier(config, receiver, checker) &&
    !deletion.questionDotToken &&
    deletion.arguments.length === 1 &&
    stringValue(deletion.arguments[0])?.toLowerCase() === idempotencyKeyHeader
  );
}

// A registration in the previous statement is visible evidence even if other setup can still
// change the header. Limiting the callback to an unconditional deletion and return excludes
// runtime options, branches and arbitrary aliases.
function adjacentAxiosInterceptorRemovesKey(call: CallExpression, checker: CheckerAdapter): boolean {
  const registration = adjacentRegistration(call);
  if (!registration || registration.arguments.length !== 1) return false;
  const request = memberReceiver(registration.expression, 'use');
  const interceptors = request && memberReceiver(request, 'request');
  const registered = interceptors && memberReceiver(interceptors, 'interceptors');
  const callee = ts.skipOuterExpressions(call.expression);
  const axios = ts.isPropertyAccessExpression(callee) ? ts.skipOuterExpressions(callee.expression) : callee;
  return (
    registered !== undefined &&
    sameIdentifier(registered, axios, checker) &&
    deletesKeyAndReturnsConfig(registration.arguments[0], checker)
  );
}

export { adjacentAxiosInterceptorRemovesKey, idempotencyKeyHeader };
