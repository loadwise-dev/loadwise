import { ts } from '../../shared/analysis/compiler.js';
import { constInitializer, staticMemberName } from '../../shared/analysis/ast-semantics.js';
import { importedFrom } from '../../security/bindings.js';
import { stringValue } from '../schema/ts-helpers.js';
import type { CallExpression, Expression, Identifier, Node, Statement } from 'typescript';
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

function requestStatement(call: CallExpression): Statement | undefined {
  let value: Node = call;
  while (ts.isAwaitExpression(value.parent) || ts.isParenthesizedExpression(value.parent)) value = value.parent;
  const parent = value.parent;
  if (ts.isReturnStatement(parent)) return parent;
  if (ts.isExpressionStatement(parent)) return parent;
  if (
    ts.isBinaryExpression(parent) &&
    parent.right === value &&
    parent.operatorToken.kind === ts.SyntaxKind.EqualsToken &&
    ts.isIdentifier(parent.left) &&
    ts.isExpressionStatement(parent.parent)
  )
    return parent.parent;
  if (!ts.isVariableDeclaration(parent) || parent.initializer !== value) return;
  const list = parent.parent;
  if (ts.isVariableDeclarationList(list) && list.declarations[0] === parent && ts.isVariableStatement(list.parent))
    return list.parent;
}

function precedingExpression(
  call: CallExpression,
  canSkip?: (expression: Expression) => boolean,
): Expression | undefined {
  const statement = requestStatement(call);
  if (!statement) return;
  const owner = statement.parent;
  if (!ts.isSourceFile(owner) && !ts.isBlock(owner)) return;
  for (let index = owner.statements.indexOf(statement) - 1; index >= 0; index--) {
    const previous = owner.statements[index];
    if (isInertStatement(previous)) continue;
    if (!ts.isExpressionStatement(previous)) return;
    const expression = ts.skipOuterExpressions(previous.expression);
    if (!canSkip?.(expression)) return expression;
  }
}

function requestReceiver(call: CallExpression): Expression {
  const callee = ts.skipOuterExpressions(call.expression);
  return ts.isPropertyAccessExpression(callee) ? ts.skipOuterExpressions(callee.expression) : callee;
}

function sameIdentifier(left: Node, right: Node, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(left) || !ts.isIdentifier(right)) return false;
  const symbol = checker.getSymbolAtLocation(left);
  return symbol !== undefined && symbol === checker.getSymbolAtLocation(right);
}

function isMutableBinding(identifier: Identifier, checker: CheckerAdapter): boolean {
  const declaration = checker.getSymbolAtLocation(identifier)?.declarations?.[0];
  if (!declaration) return false;
  if (ts.isVariableDeclaration(declaration)) {
    return !ts.isVariableDeclarationList(declaration.parent) || !(declaration.parent.flags & ts.NodeFlags.Const);
  }
  if (ts.isBindingElement(declaration)) {
    const variable = declaration.parent.parent;
    return (
      !ts.isVariableDeclaration(variable) ||
      !ts.isVariableDeclarationList(variable.parent) ||
      !(variable.parent.flags & ts.NodeFlags.Const)
    );
  }
  return false;
}

function axiosImportRoot(receiver: Expression, checker: CheckerAdapter): Expression | undefined {
  const visited = new Set<Expression>();
  let current: Expression | undefined = receiver;
  while (current && ts.isIdentifier(current) && !visited.has(current)) {
    visited.add(current);
    const binding = importedFrom(current, checker);
    if (binding?.module === 'axios' && (binding.exported === 'default' || binding.exported === '*')) {
      return isMutableBinding(current, checker) ? undefined : current;
    }
    current = constInitializer(current, checker);
  }
}

function sameAxiosInstance(left: Expression, right: Expression, checker: CheckerAdapter): boolean {
  if (ts.isIdentifier(left) && sameIdentifier(left, right, checker) && !isMutableBinding(left, checker)) return true;
  const leftRoot = axiosImportRoot(left, checker);
  const rightRoot = axiosImportRoot(right, checker);
  return leftRoot !== undefined && rightRoot !== undefined && sameIdentifier(leftRoot, rightRoot, checker);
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
  if (!ts.isExpressionStatement(first)) return false;
  const deletion = ts.skipOuterExpressions(first.expression);
  // Axios can preserve a different spelling from defaults when merging headers. Only the
  // case-insensitive AxiosHeaders.delete method identifies the effective key.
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
function precedingAxiosInterceptorRemovesKey(call: CallExpression, checker: CheckerAdapter): boolean {
  const registration = precedingExpression(call, (expression) => assignsAxiosPostDefaultKey(expression, call, checker));
  if (!registration || !ts.isCallExpression(registration) || registration.questionDotToken) return false;
  if (registration.arguments.length === 0 || registration.arguments.length > 2) return false;
  if (registration.arguments.some(ts.isSpreadElement)) return false;
  const request = memberReceiver(registration.expression, 'use');
  const interceptors = request && memberReceiver(request, 'request');
  const registered = interceptors && memberReceiver(interceptors, 'interceptors');
  return (
    registered !== undefined &&
    sameAxiosInstance(registered, requestReceiver(call), checker) &&
    deletesKeyAndReturnsConfig(registration.arguments[0], checker)
  );
}

// A POST header default is more specific than the common bucket. A literal value on the same
// instance sends one key for every payment; broader headers, defaults replacement, and
// interceptor order stay unknown.
function assignsAxiosPostDefaultKey(assignment: Expression, call: CallExpression, checker: CheckerAdapter): boolean {
  if (!ts.isBinaryExpression(assignment) || assignment.operatorToken.kind !== ts.SyntaxKind.EqualsToken) return false;
  const target = ts.skipOuterExpressions(assignment.left);
  if (!ts.isElementAccessExpression(target) || staticMemberName(target)?.toLowerCase() !== idempotencyKeyHeader)
    return false;
  const headers = memberReceiver(target.expression, 'post');
  const defaults = headers && memberReceiver(headers, 'headers');
  const axios = defaults && memberReceiver(defaults, 'defaults');
  return (
    axios !== undefined &&
    sameAxiosInstance(axios, requestReceiver(call), checker) &&
    Boolean(stringValue(assignment.right))
  );
}

function precedingAxiosPostDefaultSetsLiteralKey(call: CallExpression, checker: CheckerAdapter): boolean {
  const assignment = precedingExpression(call);
  return !!assignment && assignsAxiosPostDefaultKey(assignment, call, checker);
}

export { idempotencyKeyHeader, precedingAxiosInterceptorRemovesKey, precedingAxiosPostDefaultSetsLiteralKey };
