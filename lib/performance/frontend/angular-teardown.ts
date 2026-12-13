import { ts } from '../../shared/analysis/compiler.js';
import { propertyName } from '../schema/ts-helpers.js';
import { importedName, walkSkippingFunctions } from './frontend-helpers.js';
import { mayExit } from './effect-cleanup.js';
import type { Block, CallExpression, ClassDeclaration, Expression, Statement } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

export interface AngularTeardown {
  subscriptions: Set<string>;
  composites: Set<string>;
  notifiers: Set<string>;
  ownedNotifiers: Set<string>;
}

export function thisField(expression: Expression | undefined): string | undefined {
  return expression &&
    ts.isPropertyAccessExpression(expression) &&
    expression.expression.kind === ts.SyntaxKind.ThisKeyword
    ? expression.name.text
    : undefined;
}

export function subscriptionField(call: CallExpression, teardown: AngularTeardown): string | undefined {
  const parent = call.parent;
  if (
    ts.isCallExpression(parent) &&
    parent.arguments[0] === call &&
    ts.isPropertyAccessExpression(parent.expression) &&
    parent.expression.name.text === 'add'
  ) {
    const composite = thisField(parent.expression.expression);
    if (composite && teardown.composites.has(composite)) return composite;
  }
  if (ts.isPropertyDeclaration(parent) && parent.initializer === call) return propertyName(parent);
  if (ts.isBinaryExpression(parent) && parent.right === call && parent.operatorToken.kind === ts.SyntaxKind.EqualsToken)
    return thisField(parent.left);
}

function releasedOnPath(statement: Statement, field: string, method: string, continuation: boolean): boolean {
  if (ts.isBlock(statement))
    return statement.statements.reduceRight((next, child) => releasedOnPath(child, field, method, next), continuation);
  if (ts.isIfStatement(statement)) {
    const condition = ts.skipOuterExpressions(statement.expression);
    if (thisField(condition) === field) return releasedOnPath(statement.thenStatement, field, method, continuation);
    const otherwise = !statement.elseStatement
      ? continuation
      : releasedOnPath(statement.elseStatement, field, method, continuation);
    if (
      ts.isPrefixUnaryExpression(condition) &&
      condition.operator === ts.SyntaxKind.ExclamationToken &&
      thisField(condition.operand) === field
    )
      return otherwise;
    return otherwise && releasedOnPath(statement.thenStatement, field, method, continuation);
  }
  const expression =
    ts.isExpressionStatement(statement) || ts.isReturnStatement(statement) ? statement.expression : undefined;
  return (
    (expression !== undefined && releasesField(expression, field, method)) || (continuation && !mayExit(statement))
  );
}

function releasesField(expression: Expression, field: string, method: string): boolean {
  const value = ts.skipOuterExpressions(expression);
  if (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.AmpersandAmpersandToken)
    return thisField(ts.skipOuterExpressions(value.left)) === field && releasesField(value.right, field, method);
  if (!ts.isCallExpression(value) || !ts.isPropertyAccessExpression(value.expression)) return false;
  return value.expression.name.text === method && thisField(value.expression.expression) === field;
}

function collectReleases(body: Block, teardown: AngularTeardown): void {
  const candidates = new Map<string, Set<string>>();
  walkSkippingFunctions(body, (node) => {
    if (!ts.isCallExpression(node) || !ts.isPropertyAccessExpression(node.expression)) return;
    const method = node.expression.name.text;
    const field = thisField(node.expression.expression);
    if (!field || (method !== 'unsubscribe' && method !== 'next')) return;
    const fields = candidates.get(method) ?? new Set<string>();
    fields.add(field);
    candidates.set(method, fields);
  });
  for (const [method, fields] of candidates) {
    const released = method === 'unsubscribe' ? teardown.subscriptions : teardown.notifiers;
    for (const field of fields) if (releasedOnPath(body, field, method, false)) released.add(field);
  }
}

export function angularTeardown(classNode: ClassDeclaration, checker: CheckerAdapter): AngularTeardown {
  const teardown: AngularTeardown = {
    subscriptions: new Set(),
    composites: new Set(),
    notifiers: new Set(),
    ownedNotifiers: new Set(),
  };
  for (const member of classNode.members) {
    if (ts.isMethodDeclaration(member) && propertyName(member) === 'ngOnDestroy' && member.body)
      collectReleases(member.body, teardown);
    if (!ts.isPropertyDeclaration(member) || !member.initializer || !ts.isNewExpression(member.initializer)) continue;
    const field = propertyName(member);
    if (!field) continue;
    const type = importedName(member.initializer.expression, checker, ['rxjs']);
    if (type === 'Subscription') teardown.composites.add(field);
    if (type === 'Subject' || type === 'ReplaySubject' || type === 'AsyncSubject') teardown.ownedNotifiers.add(field);
  }
  return teardown;
}
