import { ts } from '../../performance/engine/compiler.js';
import { constInitializer, isUnshadowedGlobal } from '../../shared/analysis/ast-semantics.js';
import { isGuardedByCondition } from '../taint/guards.js';
import type { CallExpression, Expression, Identifier } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import { hasBitFlag } from '../../shared/analysis/ast-helpers.js';

const maxAliases = 4;
const fixedOutputPrefix = /^(?:echo|printf) +$/;
// Check a finite set of alphabetic tokens with no flags. The application regex never runs here.
const finiteTokenPattern = /^\/\^(?:[A-Za-z]+|\((?:\?:)?[A-Za-z]+(?:\|[A-Za-z]+)*\))\$\/$/;

function stringConversion(expression: Expression, checker: CheckerAdapter): Expression | undefined {
  if (!ts.isCallExpression(expression) || expression.questionDotToken || expression.arguments.length !== 1) return;
  if (!isUnshadowedGlobal(ts.skipOuterExpressions(expression.expression), 'String', checker)) return;
  const argument = expression.arguments[0];
  if (!ts.isSpreadElement(argument)) return argument;
}

function methodCall(expression: Expression, name: string) {
  if (!ts.isCallExpression(expression) || expression.questionDotToken || expression.arguments.length !== 1) return;
  const method = ts.skipOuterExpressions(expression.expression);
  if (ts.isPropertyAccessExpression(method) && !method.questionDotToken && method.name.text === name)
    return {
      receiver: ts.skipOuterExpressions(method.expression),
      argument: ts.skipOuterExpressions(expression.arguments[0]),
    };
}

function stringSplit(expression: Expression, checker: CheckerAdapter) {
  const split = methodCall(expression, 'split');
  return split && stringConversion(split.receiver, checker) ? split.argument : undefined;
}

function firstSplitSource(identifier: Identifier, checker: CheckerAdapter) {
  const element = checker.getSymbolAtLocation(identifier)?.valueDeclaration;
  if (!element || !ts.isBindingElement(element) || element.initializer || element.dotDotDotToken) return;
  const pattern = element.parent;
  if (!ts.isArrayBindingPattern(pattern) || pattern.elements[0] !== element) return;
  const declaration = pattern.parent;
  if (
    !ts.isVariableDeclaration(declaration) ||
    !hasBitFlag(declaration.parent.flags, ts.NodeFlags.Const) ||
    !declaration.initializer
  )
    return;
  const source = ts.skipOuterExpressions(declaration.initializer);
  const separator = stringSplit(source, checker);
  if (separator && ts.isStringLiteralLike(separator) && separator.text) return source;
}

function joinedSplit(expression: Expression, checker: CheckerAdapter): boolean {
  const join = methodCall(expression, 'join');
  if (!join || !ts.isStringLiteralLike(join.argument)) return false;
  const separator = stringSplit(join.receiver, checker);
  return !!separator && (ts.isStringLiteralLike(separator) || ts.isRegularExpressionLiteral(separator));
}

function primitiveStringOrigin(expression: Expression, checker: CheckerAdapter): Expression | undefined {
  let value = ts.skipOuterExpressions(expression);
  for (let step = 0; step < maxAliases && ts.isIdentifier(value); step++) {
    const initializer = constInitializer(value, checker);
    if (!initializer) return firstSplitSource(value, checker);
    value = initializer;
  }
  if (
    ts.isStringLiteralLike(value) ||
    ts.isTemplateExpression(value) ||
    stringConversion(value, checker) ||
    joinedSplit(value, checker)
  )
    return value;
}

function outputToken(expression: Expression): Expression | undefined {
  const value = ts.skipOuterExpressions(expression);
  if (ts.isBinaryExpression(value) && value.operatorToken.kind === ts.SyntaxKind.PlusToken) {
    const prefix = ts.skipOuterExpressions(value.left);
    if (ts.isStringLiteralLike(prefix) && fixedOutputPrefix.test(prefix.text)) return value.right;
  }
  if (!ts.isTemplateExpression(value) || !fixedOutputPrefix.test(value.head.text) || value.templateSpans.length !== 1)
    return;
  const [token] = value.templateSpans;
  if (token.literal.text === '') return token.expression;
}

function isGuardedOutputToken(expression: Expression, use: CallExpression, checker: CheckerAdapter): boolean {
  const token = outputToken(expression);
  const origin = token && primitiveStringOrigin(token, checker);
  if (!origin) return false;
  return isGuardedByCondition(use, (condition, truth) => {
    if (!truth) return false;
    const test = methodCall(condition, 'test');
    if (!test || !ts.isRegularExpressionLiteral(test.receiver) || !finiteTokenPattern.test(test.receiver.text))
      return false;
    const subject = stringConversion(test.argument, checker) ?? test.argument;
    return primitiveStringOrigin(subject, checker) === origin;
  });
}

export { isGuardedOutputToken };
