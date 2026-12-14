// `pg-dynamic-query-text`: node-postgres query text assembled from a runtime value that is neither
// a constant fragment nor an identifier validated against an allowlist or a closed regex. Needs
// resolved pg types.
import { ts } from '../shared/analysis/compiler.js';
import { hasBitFlag } from '../shared/analysis/ast-helpers.js';
import { symbolOf } from '../shared/analysis/ast-semantics.js';
import { analyzeFragment } from '../performance/datastores/pg-fragments.js';
import { queryMethod, textArgument, usesDriverQuery, queryTypes } from '../performance/datastores/pg-integrity.js';
import { allRuntimePartsValidated } from './pg-identifier-guards.js';
import { isPlaceholderList } from './injection/sql.js';
import { isReassigned } from './taint/guards.js';
import type { CallExpression, Expression } from 'typescript';
import type { RuleContext } from '../shared/types.js';

function hasSeparateValues(call: CallExpression, first: Expression): boolean {
  if (call.arguments.length >= 2) return true;
  if (!ts.isObjectLiteralExpression(first)) return false;
  return first.properties.some(
    (property) =>
      (ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property)) &&
      ts.isIdentifier(property.name) &&
      property.name.text === 'values',
  );
}

function isBoundPlaceholderFragment(operand: Expression, call: CallExpression, context: RuleContext): boolean {
  if (isPlaceholderList(operand, call, context)) return true;
  const value = ts.skipOuterExpressions(operand);
  if (!ts.isIdentifier(value)) return false;
  const declaration = context.checker.getSymbolAtLocation(value)?.valueDeclaration;
  return Boolean(
    declaration &&
    ts.isVariableDeclaration(declaration) &&
    hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const) &&
    declaration.initializer &&
    isPlaceholderList(declaration.initializer, call, context),
  );
}

function localQueryText(argument: Expression, context: RuleContext) {
  if (!ts.isIdentifier(argument)) return argument;
  const symbol = symbolOf(argument, context.checker);
  const declaration = symbol?.valueDeclaration;
  if (
    !symbol ||
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    !declaration.initializer ||
    declaration.end > argument.pos ||
    !ts.isIdentifier(declaration.name)
  )
    return;
  const initializer = ts.skipOuterExpressions(declaration.initializer);
  const options = ts.isObjectLiteralExpression(initializer);
  if (options || !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const)) {
    const scope = ts.findAncestor(declaration, (node) => ts.isFunctionLike(node) || ts.isSourceFile(node));
    if (
      !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const | ts.NodeFlags.Let) ||
      !scope ||
      isReassigned(scope, symbol, context.checker, options)
    )
      return;
  }
  return initializer;
}

function check(call: CallExpression, context: RuleContext) {
  if (!queryMethod(call)) return;
  const argument = ts.skipOuterExpressions(call.arguments[0]);
  const first = localQueryText(argument, context);
  if (!first) return;
  const text = textArgument(first);
  const query = text && localQueryText(text, context);
  if (!query) return;
  const concatenation = ts.isBinaryExpression(query) && query.operatorToken.kind === ts.SyntaxKind.PlusToken;
  if (!ts.isTemplateExpression(query) && !concatenation) return;
  const callee = call.expression;
  if (!ts.isPropertyAccessExpression(callee) && !ts.isElementAccessExpression(callee)) return;
  if (!usesDriverQuery(call, callee.expression, queryTypes, context)) return;
  if (concatenation && !(context.checker.getTypeAtLocation(query).flags & ts.TypeFlags.StringLike)) return;
  if (analyzeFragment(query, context.checker) !== undefined) return;
  const extraSafe = hasSeparateValues(call, first)
    ? (operand: Expression) => isBoundPlaceholderFragment(operand, call, context)
    : undefined;
  if (allRuntimePartsValidated(query, call, context.checker, extraSafe)) return;
  context.report(
    ts.isObjectLiteralExpression(argument) && text ? text : argument,
    'pg-dynamic-query-text',
    'A runtime value is concatenated into SQL text, which defeats parameter binding and the plan cache and allows injection. Pass data as `$1` placeholders with a values array; pick dynamic identifiers from a fixed allowlist.',
  );
}

export const checks = { CallExpression: [check] };
