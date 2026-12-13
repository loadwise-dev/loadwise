import { ts } from '../../shared/analysis/compiler.js';
import {
  constInitializer,
  isUnshadowedGlobal,
  memberAccess,
  singleUseConstValue,
} from '../../shared/analysis/ast-semantics.js';
import { fallbackOperators, maxBoundDepth, mayChange } from './collection-bindings.js';
import { isStandardArrayCall, standardInterface } from './repeated.js';
import type { CheckerAdapter } from '../../shared/types.js';
import type { Expression, Node } from 'typescript';

function isEnvironmentRead(value: Expression, checker: CheckerAdapter): boolean {
  if (ts.isBinaryExpression(value) && fallbackOperators.has(value.operatorToken.kind)) {
    if (!isEmptyString(ts.skipOuterExpressions(value.right))) return false;
    value = ts.skipOuterExpressions(value.left);
  }
  const field = memberAccess(value);
  const env = field && memberAccess(field.receiver);
  return env?.name === 'env' && isUnshadowedGlobal(env.receiver, 'process', checker);
}

function isEmptyString(value: Expression): boolean {
  return ts.isStringLiteralLike(value) && value.text === '';
}

// A local reader may select between environment keys, with an empty default. One
// other return source is enough to keep the normal data-dependent warning.
function readsEnvironment(expression: Expression, checker: CheckerAdapter): boolean {
  const value = ts.isIdentifier(expression) ? constInitializer(expression, checker) : expression;
  if (!value) return false;
  if (!ts.isCallExpression(value)) return isEnvironmentRead(value, checker);
  if (value.arguments.length || !ts.isIdentifier(value.expression)) return false;
  const symbol = checker.getSymbolAtLocation(value.expression);
  const fn = symbol?.valueDeclaration;
  if (
    !fn ||
    !ts.isFunctionDeclaration(fn) ||
    !fn.body ||
    fn.parameters.length ||
    fn.getSourceFile() !== value.getSourceFile() ||
    mayChange(symbol, fn.getSourceFile(), checker)
  )
    return false;
  let readsKey = false;
  function invalidReturn(node: Node): boolean {
    if (ts.isFunctionLike(node)) return false;
    if (!ts.isReturnStatement(node)) return ts.forEachChild(node, invalidReturn) ?? false;
    if (!node.expression) return true;
    const result = ts.skipOuterExpressions(node.expression);
    if (isEmptyString(result)) return false;
    const source = ts.isIdentifier(result) ? constInitializer(result, checker) : result;
    if (!source || !isEnvironmentRead(source, checker)) return true;
    readsKey = true;
    return false;
  }
  return !invalidReturn(fn.body) && readsKey;
}

// Environment lists can be large. Keep the advisory and distinguish their
// configuration-dependent size from a list parsed from request or stored data.
export function isEnvironmentList(receiver: Expression, checker: CheckerAdapter): boolean {
  // A const array can still be modified through an alias or an escaped reference.
  let value = singleUseConstValue(receiver, checker);
  for (let depth = 0; value && depth < maxBoundDepth; depth++) {
    if (!ts.isCallExpression(value) || !ts.isPropertyAccessExpression(value.expression)) return false;
    const method = value.expression.name.text;
    const input = ts.skipOuterExpressions(value.expression.expression);
    if (method === 'split') {
      const [separator] = value.arguments;
      return (
        !!separator &&
        ts.isStringLiteralLike(separator) &&
        separator.text.length > 0 &&
        standardInterface(value, checker) === 'String' &&
        readsEnvironment(input, checker)
      );
    }
    if ((method !== 'map' && method !== 'filter') || !isStandardArrayCall(value, checker)) return false;
    value = input;
  }
  return false;
}
