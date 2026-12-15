import { syntaxKindSet, ts, isDefaultLibrary } from '../../shared/analysis/compiler.js';
import { enclosingFunction, isAsyncFunction } from '../../shared/analysis/ast-helpers.js';
import { outermostExpression, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import type { CallExpression, CatchClause, Node, ReturnStatement, Statement, SwitchStatement } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext, TypeAdapter } from '../../shared/types.js';

const ruleId = 'promise-return-escapes-catch';
const standardPromiseInterfaces = new Set(['Promise', 'PromiseLike']);

function returnsInsideLocalCatch(statement: ReturnStatement) {
  let guarded = false;
  let child: Node = statement;
  for (let parent = child.parent; parent; child = parent, parent = parent.parent) {
    if (ts.isFunctionLike(parent))
      return guarded && !('asteriskToken' in parent && parent.asteriskToken) && isAsyncFunction(parent);
    if (ts.isTryStatement(parent) && child === parent.tryBlock && parent.catchClause) guarded = true;
  }
  return false;
}

function guardingCatch(statement: ReturnStatement): CatchClause | undefined {
  let child: Node = statement;
  for (let parent = child.parent; parent && !ts.isFunctionLike(parent); child = parent, parent = parent.parent) {
    if (ts.isTryStatement(parent) && child === parent.tryBlock && parent.catchClause) return parent.catchClause;
  }
}

function containsCall(node: Node, matches: (call: CallExpression) => boolean): boolean {
  if (ts.isFunctionLike(node)) return false;
  return (
    (ts.isCallExpression(node) && matches(node)) ||
    !!ts.forEachChild(node, (child) => containsCall(child, matches) || undefined)
  );
}

// `try { return withCache(load) } catch { return load() }`: the catch is a fallback that reruns the
// returned work, so awaiting would run that work a second time after it rejects.
function catchRepeatsEscapedCall(statement: ReturnStatement) {
  if (!statement.expression) return false;
  const value = ts.skipOuterExpressions(statement.expression);
  const guard = guardingCatch(statement);
  if (!guard || !ts.isCallExpression(value)) return false;
  const sourceFile = statement.getSourceFile();
  const repeatedCallees = new Set([value.expression.getText(sourceFile)]);
  for (const argument of value.arguments) if (ts.isIdentifier(argument)) repeatedCallees.add(argument.text);
  return containsCall(guard.block, (call) =>
    repeatedCallees.has(ts.skipOuterExpressions(call.expression).getText(sourceFile)),
  );
}

const downstreamRecoveryReason =
  'The following promise catch calls another operation. If the local catch recovers, adding await can skip that retry or fallback.';

function switchAlwaysThrows(statement: SwitchStatement, tailThrows: boolean): boolean {
  const clauses = statement.caseBlock.clauses;
  if (!tailThrows && !clauses.some(ts.isDefaultClause)) return false;
  for (let index = clauses.length - 1; index >= 0; index--) {
    if (!statementsAlwaysThrow(clauses[index].statements, tailThrows)) return false;
    // Earlier cases can fall through into this case, which always throws.
    tailThrows = true;
  }
  return true;
}

// Only offer an edit through a downstream handler when the local catch provably rejects on every path.
function statementsAlwaysThrow(steps: readonly Statement[], tailThrows = false): boolean {
  for (let index = steps.length - 1; index >= 0; index--) {
    const step = steps[index];
    if (ts.isThrowStatement(step)) tailThrows = true;
    else if (ts.isBlock(step)) tailThrows = statementsAlwaysThrow(step.statements, tailThrows);
    else if (ts.isIfStatement(step)) {
      tailThrows =
        statementsAlwaysThrow([step.thenStatement], tailThrows) &&
        (step.elseStatement ? statementsAlwaysThrow([step.elseStatement], tailThrows) : tailThrows);
    } else if (ts.isSwitchStatement(step)) {
      tailThrows = switchAlwaysThrows(step, tailThrows);
    } else if (!ts.isExpressionStatement(step) && !ts.isVariableStatement(step) && !ts.isEmptyStatement(step)) {
      tailThrows = false;
    }
  }
  return tailThrows;
}

function mayRecoverLocally(statement: ReturnStatement): boolean {
  for (
    let child: Node = statement, parent = child.parent;
    parent && !ts.isFunctionLike(parent);
    child = parent, parent = parent.parent
  ) {
    if (!ts.isTryStatement(parent)) continue;
    if (parent.finallyBlock) return true;
    if (child !== parent.tryBlock || !parent.catchClause) continue;
    if (!statementsAlwaysThrow(parent.catchClause.block.statements)) return true;
  }
  return false;
}

// A recovering local catch can bypass the following handler regardless of which operation it calls.
function hasDownstreamRecovery(statement: ReturnStatement): boolean {
  const enclosing = enclosingFunction(statement);
  const handler = enclosing && outermostExpression(enclosing);
  const then = handler?.parent;
  if (
    !then ||
    !ts.isCallExpression(then) ||
    then.arguments[0] !== handler ||
    !ts.isPropertyAccessExpression(then.expression) ||
    then.expression.name.text !== 'then'
  )
    return false;
  const chain = outermostExpression(then);
  const member = chain.parent;
  if (!ts.isPropertyAccessExpression(member) || member.expression !== chain || member.name.text !== 'catch')
    return false;
  const catcher = member.parent;
  if (!ts.isCallExpression(catcher) || catcher.expression !== member) return false;
  const fallback = unwrapExpression(catcher.arguments[0]);
  if (!fallback || !(ts.isArrowFunction(fallback) || ts.isFunctionExpression(fallback))) return false;
  return containsCall(fallback.body, () => true) && mayRecoverLocally(statement);
}

function isStandardPromise(type: TypeAdapter, checker: CheckerAdapter): boolean {
  if (type.isUnion()) return (type.types ?? []).every((member) => isStandardPromise(member, checker));
  return (
    type.getProperty('then')?.declarations?.some((declaration) => {
      const owner = declaration.parent;
      return (
        ts.isInterfaceDeclaration(owner) &&
        standardPromiseInterfaces.has(owner.name.text) &&
        isDefaultLibrary(checker, declaration.getSourceFile())
      );
    }) ?? false
  );
}

// `return new Promise((resolve) => ...)` without a `reject` parameter and without a synchronous
// throw never rejects asynchronously.
function isResolveOnlyNewPromise(value: Node): boolean {
  if (!ts.isNewExpression(value) || !ts.isIdentifier(value.expression) || value.expression.text !== 'Promise') {
    return false;
  }
  const executor = value.arguments?.[0] && ts.skipOuterExpressions(value.arguments[0]);
  if (!executor || (!ts.isArrowFunction(executor) && !ts.isFunctionExpression(executor))) return false;
  if (executor.parameters.length > 1 || executor.parameters[0]?.dotDotDotToken) return false;
  let throwsSync = false;
  (function visit(node: Node): void {
    if (throwsSync || (node !== executor && ts.isFunctionLike(node))) return;
    if (ts.isThrowStatement(node)) throwsSync = true;
    else ts.forEachChild(node, visit);
  })(executor.body);
  return !throwsSync;
}

const literalKinds = syntaxKindSet(() => [
  ts.SyntaxKind.TrueKeyword,
  ts.SyntaxKind.FalseKeyword,
  ts.SyntaxKind.NullKeyword,
]);

// `const Promise = globalThis.Promise` or an ambient `declare var Promise: PromiseConstructor` still names the
// global constructor.
function isGlobalPromiseAlias(declaration: Node): boolean {
  if (!ts.isVariableDeclaration(declaration)) return false;
  const initializer = declaration.initializer && ts.skipOuterExpressions(declaration.initializer);
  if (initializer) {
    return (
      ts.isPropertyAccessExpression(initializer) &&
      ts.isIdentifier(initializer.expression) &&
      initializer.expression.text === 'globalThis' &&
      initializer.name.text === 'Promise'
    );
  }
  return (
    declaration.getSourceFile().isDeclarationFile &&
    declaration.type !== undefined &&
    ts.isTypeReferenceNode(declaration.type) &&
    declaration.type.typeName.getText() === 'PromiseConstructor'
  );
}

// `Promise.resolve()` or `Promise.resolve('done')` is already fulfilled. Any other argument may be a
// promise that it adopts, rejection included, and a local `Promise` binding may resolve to anything.
function isFulfilledPromise(value: Node, checker: CheckerAdapter): boolean {
  if (!ts.isCallExpression(value) || !ts.isPropertyAccessExpression(value.expression)) return false;
  const { expression: receiver, name } = value.expression;
  if (!ts.isIdentifier(receiver) || receiver.text !== 'Promise' || name.text !== 'resolve') return false;
  const declarations = checker.getSymbolAtLocation(receiver)?.declarations ?? [];
  const isGlobal = (declaration: Node) =>
    isDefaultLibrary(checker, declaration.getSourceFile()) || isGlobalPromiseAlias(declaration);
  if (!declarations.length || !declarations.every(isGlobal)) return false;
  const [argument] = value.arguments;
  return !argument || ts.isLiteralExpression(argument) || literalKinds.has(argument.kind);
}

function checkPromiseReturnEscapesCatch(statement: ReturnStatement, { checker, report }: PerformanceRuleContext) {
  if (!statement.expression) return;
  const value = ts.skipOuterExpressions(statement.expression);
  if (ts.isAwaitExpression(value) || !returnsInsideLocalCatch(statement)) return;
  if (isResolveOnlyNewPromise(value) || isFulfilledPromise(value, checker)) return;
  if (!isStandardPromise(checker.getTypeAtLocation(value), checker)) return;
  report(
    statement,
    ruleId,
    'A rejection from this returned promise bypasses the local catch because the try does not await it. Use `return await` inside the try if the catch should handle the rejection.',
    catchRepeatsEscapedCall(statement)
      ? 'The catch runs the same work again as a fallback, so letting this rejection escape is likely deliberate: awaiting it would run that work twice.'
      : hasDownstreamRecovery(statement)
        ? downstreamRecoveryReason
        : undefined,
  );
}

export { checkPromiseReturnEscapesCatch, catchRepeatsEscapedCall, hasDownstreamRecovery };
