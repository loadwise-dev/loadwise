import { ts } from '../engine/compiler.js';
import { stringValue } from '../schema/ts-helpers.js';
import type { CallExpression, Expression, Node, Statement } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const idempotencyKeyHeader = 'idempotency-key';

function memberReceiver(expression: Expression, name: string): Expression | undefined {
  const value = ts.skipOuterExpressions(expression);
  if (ts.isPropertyAccessExpression(value) && !value.questionDotToken && value.name.text === name) {
    return ts.skipOuterExpressions(value.expression);
  }
}

function isInertStatement(statement: Statement): boolean {
  if (ts.isEmptyStatement(statement)) return true;
  if (!ts.isVariableStatement(statement) || !(statement.declarationList.flags & ts.NodeFlags.Const)) return false;
  return statement.declarationList.declarations.every(({ name, initializer }) => {
    const value = initializer && ts.skipOuterExpressions(initializer);
    return (
      ts.isIdentifier(name) &&
      value !== undefined &&
      (ts.isStringLiteralLike(value) ||
        ts.isNumericLiteral(value) ||
        value.kind === ts.SyntaxKind.TrueKeyword ||
        value.kind === ts.SyntaxKind.FalseKeyword ||
        value.kind === ts.SyntaxKind.NullKeyword)
    );
  });
}

function precedingRegistration(call: CallExpression): CallExpression | undefined {
  const expression = ts.isAwaitExpression(call.parent) ? call.parent : call;
  const statement = expression.parent;
  if (!ts.isExpressionStatement(statement)) return;
  const owner = statement.parent;
  if (!ts.isSourceFile(owner) && !ts.isBlock(owner)) return;
  for (let index = owner.statements.indexOf(statement) - 1; index >= 0; index--) {
    const previous = owner.statements[index];
    if (isInertStatement(previous)) continue;
    if (!ts.isExpressionStatement(previous)) return;
    const registration = ts.skipOuterExpressions(previous.expression);
    return ts.isCallExpression(registration) && !registration.questionDotToken ? registration : undefined;
  }
}

function sameIdentifier(left: Node, right: Node, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(left) || !ts.isIdentifier(right)) return false;
  const symbol = checker.getSymbolAtLocation(left);
  return symbol !== undefined && symbol === checker.getSymbolAtLocation(right);
}

function deletesKeyAndReturnsConfig(
  callback: Expression,
  checker: CheckerAdapter,
  headerName: string | undefined,
): boolean {
  const handler = ts.skipOuterExpressions(callback);
  if (!ts.isArrowFunction(handler) && !ts.isFunctionExpression(handler)) return false;
  if (handler.parameters.length !== 1 || !ts.isBlock(handler.body) || handler.body.statements.length !== 2)
    return false;
  const config = handler.parameters[0].name;
  const [first, last] = handler.body.statements;
  if (!ts.isReturnStatement(last) || !last.expression || !sameIdentifier(config, last.expression, checker))
    return false;
  if (!ts.isExpressionStatement(first)) return false;
  const deletion = ts.skipOuterExpressions(first.expression);
  if (ts.isDeleteExpression(deletion)) {
    const access = ts.skipOuterExpressions(deletion.expression);
    if (headerName === undefined || !ts.isElementAccessExpression(access) || access.questionDotToken) return false;
    const receiver = memberReceiver(access.expression, 'headers');
    return (
      receiver !== undefined &&
      sameIdentifier(config, receiver, checker) &&
      stringValue(access.argumentExpression) === headerName
    );
  }
  if (!ts.isCallExpression(deletion)) return false;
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

// A preceding registration in the same block is visible evidence even if other setup can still
// change the header. Stop at effective statements and registrations that may have runtime options.
function precedingAxiosInterceptorRemovesKey(
  call: CallExpression,
  checker: CheckerAdapter,
  headerName: string | undefined,
): boolean {
  const registration = precedingRegistration(call);
  if (!registration || registration.arguments.length === 0 || registration.arguments.length > 2) return false;
  if (registration.arguments.some(ts.isSpreadElement)) return false;
  const request = memberReceiver(registration.expression, 'use');
  const interceptors = request && memberReceiver(request, 'request');
  const registered = interceptors && memberReceiver(interceptors, 'interceptors');
  const callee = ts.skipOuterExpressions(call.expression);
  const axios = ts.isPropertyAccessExpression(callee) ? ts.skipOuterExpressions(callee.expression) : callee;
  return (
    registered !== undefined &&
    sameIdentifier(registered, axios, checker) &&
    deletesKeyAndReturnsConfig(registration.arguments[0], checker, headerName)
  );
}

export { idempotencyKeyHeader, precedingAxiosInterceptorRemovesKey };
