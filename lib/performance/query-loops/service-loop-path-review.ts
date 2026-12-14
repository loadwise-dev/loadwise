import { ts } from '../../shared/analysis/compiler.js';
import { isPredefinedMigrationSource } from '../analysis/review-context.js';
import {
  constInitializer,
  effectiveProperty,
  isUnshadowedGlobal,
  unwrapExpression,
} from '../../shared/analysis/ast-semantics.js';
import { returnStatements } from '../../shared/analysis/function-syntax.js';
import {
  isProjectFunction,
  isSourcePayloadFindByID,
  operationFamily,
  serviceSignatureDeclaration,
  sourceManifest,
} from './service-call-resolution.js';
import type { CallExpression, Expression, ReturnStatement, Statement } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { FunctionWithBody } from '../../shared/types/function-summaries.js';

const DEEP_REASON =
  'The database work is reached through project functions deeper than the callee or the short wrapper it calls, which can be incidental bookkeeping or work that runs only on some paths. Review the listed operations before batching.';

function payloadSuppliesNoRow(node: CallExpression, checker: CheckerAdapter): boolean {
  const options = unwrapExpression(node.arguments[0]);
  if (!options || !ts.isObjectLiteralExpression(options)) return false;
  if (
    options.properties.some(
      (property) =>
        ts.isSpreadAssignment(property) ||
        (ts.isPropertyAssignment(property) &&
          (ts.isIdentifier(property.name) || ts.isStringLiteralLike(property.name)) &&
          property.name.text === '__proto__'),
    )
  )
    return false;
  const data = effectiveProperty(options, 'data', { guardSpreadGetters: true });
  if (data === undefined) return true;
  if (data === 'unknown' || !ts.isPropertyAssignment(data)) return false;
  const value = unwrapExpression(data.initializer);
  return !!value && isUnshadowedGlobal(value, 'undefined', checker);
}

// A Payload lookup may choose between a draft read and a regular document read.
// Look for an awaited adapter call on each arm, outside nested callbacks and guards.
function adapterRead(branch: Statement, method: 'findOne' | 'queryDrafts', checker: CheckerAdapter): boolean {
  for (const statement of ts.isBlock(branch) ? branch.statements : [branch]) {
    if (!ts.isVariableStatement(statement) && !ts.isExpressionStatement(statement)) return false;
    const value = ts.isVariableStatement(statement)
      ? statement.declarationList.declarations[0]?.initializer
      : statement.expression;
    if (!value) continue;
    const result =
      ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.EqualsToken ? value.right : value;
    if (!ts.isAwaitExpression(result) || !ts.isCallExpression(result.expression)) continue;
    const call = result.expression;
    if (
      ts.isOptionalChain(call) ||
      !ts.isPropertyAccessExpression(call.expression) ||
      ts.isOptionalChain(call.expression) ||
      call.expression.name.text !== method
    )
      continue;
    // The resolved signature may be a standalone function type. The member names the adapter.
    const target = checker.getSymbolAtLocation(call.expression.name)?.declarations?.[0];
    if (target && operationFamily(method, target) === 'payload') return true;
  }
  return false;
}

function payloadAccessResult(expression: Expression, checker: CheckerAdapter): boolean {
  if (!ts.isIdentifier(expression)) return false;
  const value = constInitializer(expression, checker);
  if (!value) return false;
  const check =
    ts.isConditionalExpression(value) && value.whenFalse.kind === ts.SyntaxKind.TrueKeyword ? value.whenTrue : value;
  if (!ts.isAwaitExpression(check) || !ts.isCallExpression(check.expression)) return false;
  const target = serviceSignatureDeclaration(check.expression, checker);
  if (!isProjectFunction(target)) return false;
  const declaration = ts.isArrowFunction(target) ? target.parent : target;
  return (
    (ts.isVariableDeclaration(declaration) || ts.isFunctionDeclaration(declaration)) &&
    declaration.name?.getText() === 'executeAccess' &&
    sourceManifest(target.getSourceFile())?.name === 'payload'
  );
}

// A denied read returns no row. It cannot satisfy the lookup from a cache or a supplied document.
function deniedPayloadRead(exit: ReturnStatement, checker: CheckerAdapter): boolean {
  if (unwrapExpression(exit.expression)?.kind !== ts.SyntaxKind.NullKeyword) return false;
  const arm = ts.isBlock(exit.parent) ? exit.parent : exit;
  const guard = arm.parent;
  if (!ts.isIfStatement(guard) || guard.thenStatement !== arm || guard.elseStatement) return false;
  const test = unwrapExpression(guard.expression);
  return (
    ts.isBinaryExpression(test) &&
    test.operatorToken.kind === ts.SyntaxKind.EqualsEqualsEqualsToken &&
    test.right.kind === ts.SyntaxKind.FalseKeyword &&
    payloadAccessResult(test.left, checker)
  );
}

function payloadReadBranches(fn: FunctionWithBody, checker: CheckerAdapter): boolean {
  return (
    ts.isBlock(fn.body) &&
    fn.body.statements.some(
      (statement) =>
        ts.isIfStatement(statement) &&
        !!statement.elseStatement &&
        adapterRead(statement.thenStatement, 'queryDrafts', checker) &&
        adapterRead(statement.elseStatement, 'findOne', checker) &&
        !returnStatements(fn).some((exit) => exit.end <= statement.pos && !deniedPayloadRead(exit, checker)),
    )
  );
}

function wrapperSetup(statement: Statement): boolean {
  if (ts.isVariableStatement(statement)) return true;
  if (!ts.isIfStatement(statement) || statement.elseStatement) return false;
  const arm = statement.thenStatement;
  return (
    ts.isThrowStatement(arm) ||
    (ts.isBlock(arm) && arm.statements.length === 1 && ts.isThrowStatement(arm.statements[0]))
  );
}

function forwardsPayloadLookup(entry: FunctionWithBody, checker: CheckerAdapter): boolean {
  if ('asteriskToken' in entry && entry.asteriskToken) return false;
  let fn = entry;
  // Follow only the direct public method -> local wrapper -> collection operation path.
  for (let depth = 0; depth < 2; depth++) {
    const body = fn.body;
    if (!ts.isBlock(body) || (depth === 0 && body.statements.length !== 1)) return false;
    if (depth && !body.statements.slice(0, -1).every(wrapperSetup)) return false;
    const last = body.statements.at(-1);
    if (!last || !ts.isReturnStatement(last) || !last.expression || !ts.isCallExpression(last.expression)) return false;
    const call = last.expression;
    if (!ts.isIdentifier(call.expression) || call.questionDotToken) return false;
    const target = serviceSignatureDeclaration(call, checker);
    if (!isProjectFunction(target) || ('asteriskToken' in target && target.asteriskToken)) return false;
    fn = target;
  }
  return payloadReadBranches(fn, checker);
}

// Only follow direct returns and a fallback on the untouched, omitted `data` binding. A
// transitive summary alone cannot exclude a guard that returns before the database call.
function reachesPayloadLookup(declaration: FunctionWithBody, checker: CheckerAdapter, depth = 0): boolean {
  if (depth > 3 || ('asteriskToken' in declaration && declaration.asteriskToken)) return false;
  const body = declaration.body;
  const statement = ts.isBlock(body) && body.statements.length === 1 ? body.statements[0] : undefined;
  let result = unwrapExpression(
    ts.isBlock(body) ? (statement && ts.isReturnStatement(statement) ? statement.expression : undefined) : body,
  );
  if (
    depth === 0 &&
    result &&
    ts.isBinaryExpression(result) &&
    result.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken
  ) {
    const data = checker.getSymbolAtLocation(result.left)?.valueDeclaration;
    if (
      !data ||
      !ts.isBindingElement(data) ||
      data.initializer ||
      data.dotDotDotToken ||
      !ts.isIdentifier(data.propertyName ?? data.name) ||
      (data.propertyName ?? data.name).getText() !== 'data' ||
      !ts.isObjectBindingPattern(data.parent) ||
      data.parent.parent !== declaration.parameters[0]
    )
      return false;
    result = unwrapExpression(result.right);
  }
  if (result && ts.isAwaitExpression(result)) result = unwrapExpression(result.expression);
  if (!result || !ts.isCallExpression(result) || result.questionDotToken) return false;
  if (ts.isPropertyAccessExpression(result.expression) && result.expression.questionDotToken) return false;
  const target = serviceSignatureDeclaration(result, checker);
  if (!target) return false;
  if (isProjectFunction(target)) return reachesPayloadLookup(target, checker, depth + 1);
  return (
    ts.isPropertyAccessExpression(result.expression) &&
    result.expression.name.text === 'findOne' &&
    operationFamily('findOne', target) !== undefined
  );
}

function reviewServiceOperationPath(
  node: CallExpression,
  declaration: FunctionWithBody,
  reached: { deep: boolean; count: number },
  checker: CheckerAdapter,
): { deepReason?: string; payloadAdvice?: string } {
  if (!reached.deep) return {};
  const payloadLookup = isSourcePayloadFindByID(declaration);
  if (
    payloadLookup &&
    payloadSuppliesNoRow(node, checker) &&
    (reached.count === 1 ? reachesPayloadLookup(declaration, checker) : forwardsPayloadLookup(declaration, checker))
  )
    return {};
  // Leave a versioned migration's explanation to the source review without losing its context.
  return {
    deepReason: isPredefinedMigrationSource(node.getSourceFile().fileName) ? undefined : DEEP_REASON,
    payloadAdvice: payloadLookup ? ' Review which inputs reach the database before batching.' : undefined,
  };
}

export { reviewServiceOperationPath };
