import { ts } from '../engine/compiler.js';
import { isPredefinedMigrationSource } from '../analysis/review-context.js';
import { effectiveProperty, isUnshadowedGlobal, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import {
  isProjectFunction,
  isSourcePayloadFindByID,
  operationFamily,
  serviceSignatureDeclaration,
} from './service-call-resolution.js';
import type { CallExpression } from 'typescript';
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

// Only follow direct returns and a fallback on the untouched, omitted `data` binding. A
// transitive summary alone cannot exclude a guard that returns before the database call.
function reachesPayloadLookup(declaration: FunctionWithBody, checker: CheckerAdapter, depth = 0): boolean {
  if (depth > 3) return false;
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
    reached.count === 1 &&
    payloadSuppliesNoRow(node, checker) &&
    reachesPayloadLookup(declaration, checker)
  )
    return {};
  // Leave a versioned migration's explanation to the source review without losing its context.
  return {
    deepReason: isPredefinedMigrationSource(node.getSourceFile().fileName) ? undefined : DEEP_REASON,
    payloadAdvice: payloadLookup ? ' Review which inputs reach the database before batching.' : undefined,
  };
}

export { reviewServiceOperationPath };
