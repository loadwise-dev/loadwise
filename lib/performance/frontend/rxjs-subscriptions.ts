// RxJS subscription lifetimes: whether a `.subscribe()` source ends on its own (HttpClient, `take`,
// `takeUntil`) or keeps emitting until unsubscribed, for angular-subscribe-without-cleanup.
import { ts } from '../../shared/analysis/compiler.js';
import { thisField, type AngularTeardown } from './angular-teardown.js';
import { declaredInPackage, packageOf } from '../schema/ts-helpers.js';
import { importedName, walkSkippingFunctions } from './frontend-helpers.js';
import type { ArrowFunction, CallExpression, Expression, FunctionExpression, Node } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const RXJS_OPERATOR_MODULES = ['rxjs', 'rxjs/operators', '@angular/core/rxjs-interop'];

const ENDLESS_RXJS_CREATORS = new Set(['interval', 'fromEvent', 'fromEventPattern']);
const COMPLETING_OPERATORS = new Set([
  'takeUntil',
  'takeUntilDestroyed',
  'take',
  'takeWhile',
  'first',
  'single',
  'elementAt',
]);
const FLATTENING_OPERATORS = new Set([
  'concatAll',
  'concatMap',
  'concatMapTo',
  'exhaust',
  'exhaustAll',
  'exhaustMap',
  'mergeAll',
  'mergeMap',
  'mergeMapTo',
  'switchAll',
  'switchMap',
  'switchMapTo',
]);
const ENDLESS_PACKAGES = ['@ngrx/store', '@angular/forms'];
const COMPLETING_PACKAGES = ['@angular/common'];

type SubscriptionKind = 'endless' | 'unknown';
type OperatorEffect = 'complete' | 'flatten';

// Keep the lifetime effects in pipeline order, including across separate pipe() calls.
function unwrapPipes(
  expression: Expression,
  checker: CheckerAdapter,
  teardown?: AngularTeardown,
): { source: Expression; effects: OperatorEffect[] } {
  const effects: OperatorEffect[] = [];
  let source = ts.skipOuterExpressions(expression);
  while (ts.isCallExpression(source) && ts.isPropertyAccessExpression(source.expression)) {
    const method = source.expression.name.text;
    if (method === 'pipe') effects.unshift(...operatorEffects(source.arguments, checker, teardown));
    else if (method !== 'asObservable') break;
    source = ts.skipOuterExpressions(source.expression.expression);
  }
  return { source, effects };
}

function operatorEffects(
  pipeArguments: readonly Expression[],
  checker: CheckerAdapter,
  teardown?: AngularTeardown,
): OperatorEffect[] {
  const effects: OperatorEffect[] = [];
  for (const argument of pipeArguments) {
    const operator = ts.skipOuterExpressions(argument);
    if (!ts.isCallExpression(operator)) continue;
    const name = importedName(operator.expression, checker, RXJS_OPERATOR_MODULES);
    if (!name) continue;
    if (name === 'takeUntil' && teardown) {
      const notifier = thisField(operator.arguments[0]);
      if (notifier && teardown.ownedNotifiers.has(notifier) && !teardown.notifiers.has(notifier)) continue;
    }
    // RxJS implements a nonpositive takeLast count as an immediately completing stream.
    if (COMPLETING_OPERATORS.has(name) || (name === 'takeLast' && isNonpositiveCount(operator.arguments[0]))) {
      effects.push('complete');
    } else if (FLATTENING_OPERATORS.has(name) && !hasFiniteInnerStream(name, operator, checker)) {
      effects.push('flatten');
    }
  }
  return effects;
}

function hasFiniteInnerStream(name: string, operator: CallExpression, checker: CheckerAdapter): boolean {
  const argument = operator.arguments[0] && ts.skipOuterExpressions(operator.arguments[0]);
  if (!argument) return false;
  if (name.endsWith('MapTo')) return isFiniteRxjsSource(argument, checker);
  if (!name.endsWith('Map') || (!ts.isArrowFunction(argument) && !ts.isFunctionExpression(argument))) {
    return false;
  }
  const returned = returnedExpressions(argument);
  return returned.length > 0 && returned.every((value) => isFiniteRxjsSource(value, checker));
}

function isFiniteRxjsSource(value: Expression, checker: CheckerAdapter): boolean {
  if (ts.isCallExpression(value)) return importedName(value.expression, checker, ['rxjs']) === 'of';
  return importedName(value, checker, ['rxjs']) === 'EMPTY';
}

function isNonpositiveCount(argument: Expression | undefined): boolean {
  if (!argument) return false;
  const count = ts.skipOuterExpressions(argument);
  if (ts.isNumericLiteral(count)) return Number(count.text) === 0;
  return (
    ts.isPrefixUnaryExpression(count) &&
    count.operator === ts.SyntaxKind.MinusToken &&
    ts.isNumericLiteral(count.operand)
  );
}

function isRxjsSubject(source: Expression, checker: CheckerAdapter) {
  const symbol = checker.getTypeAtLocation(source).getSymbol();
  if (!symbol || !symbol.name.endsWith('Subject')) return false;
  return (symbol.declarations ?? []).every((declaration: Node) => packageOf(declaration) === 'rxjs');
}

function isEndlessCreator(callee: Expression, checker: CheckerAdapter): boolean {
  const name = importedName(callee, checker, ['rxjs']);
  return name !== undefined && ENDLESS_RXJS_CREATORS.has(name);
}

// 'completing' sources finish after one response (HttpClient); 'endless' ones keep emitting until
// unsubscribed.
function classifySource(source: Expression, checker: CheckerAdapter): 'completing' | SubscriptionKind {
  if (ts.isCallExpression(source)) {
    if (isEndlessCreator(source.expression, checker)) return 'endless';
    if (declaredInPackage(source.expression, checker, COMPLETING_PACKAGES)) return 'completing';
    if (declaredInPackage(source.expression, checker, ENDLESS_PACKAGES)) return 'endless';
    return 'unknown';
  }
  if (isRxjsSubject(source, checker) || declaredInPackage(source, checker, ENDLESS_PACKAGES)) return 'endless';
  return 'unknown';
}

// undefined: not an RxJS subscription, or one that ends on its own. Otherwise 'endless' or
// 'unknown'.
function unmanagedSubscription(
  call: CallExpression,
  checker: CheckerAdapter,
  teardown?: AngularTeardown,
): SubscriptionKind | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (!ts.isPropertyAccessExpression(callee) || callee.name.text !== 'subscribe') return;
  if (!declaredInPackage(callee, checker, ['rxjs'])) return;
  const { source, effects } = unwrapPipes(callee.expression, checker, teardown);
  let kind = classifySource(source, checker);
  for (const effect of effects) {
    if (effect === 'complete') kind = 'completing';
    // Completing the outer stream can leave an active inner subscription.
    else if (kind === 'completing') kind = 'unknown';
  }
  return kind === 'completing' ? undefined : kind;
}

// The expressions a callback returns, which are the list items it renders.
function returnedExpressions(callback: ArrowFunction | FunctionExpression): Expression[] {
  if (!ts.isBlock(callback.body)) return [ts.skipOuterExpressions(callback.body)];
  const returned: Expression[] = [];
  walkSkippingFunctions(callback.body, (node: Node) => {
    if (ts.isReturnStatement(node) && node.expression) returned.push(ts.skipOuterExpressions(node.expression));
  });
  return returned;
}

export { returnedExpressions, unmanagedSubscription };
