import { ts } from '../../shared/analysis/compiler.js';
import { isMemberCall } from '../../shared/analysis/ast-helpers.js';
import { constInitializer, isUnshadowedGlobal, referencesOf } from '../../shared/analysis/ast-semantics.js';
import { syncCallback } from './collection-bindings.js';
import { enumeratedArgument } from './collection-bounds.js';
import { isStandardArrayCall } from './repeated.js';
import type { CallExpression, Expression, Identifier } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

// Component style options split scalar defaults from multi-value axes. The
// number of axes controls the copy width, even when the product has many rows.
function styleOptions(keys: Identifier, arrays: boolean, checker: CheckerAdapter) {
  const filter = constInitializer(keys, checker);
  if (
    !filter ||
    !isMemberCall(filter) ||
    filter.expression.name.text !== 'filter' ||
    !isStandardArrayCall(filter, checker)
  )
    return;
  const list = filter.expression.expression;
  if (!isMemberCall(list) || list.expression.name.text !== 'keys') return;
  const options = enumeratedArgument(list, checker);
  if (!options || !ts.isIdentifier(options)) return;
  const className = checker.getTypeAtLocation(options).getProperty('className')?.valueDeclaration;
  if (
    !className ||
    !ts.isPropertySignature(className) ||
    className.questionToken ||
    className.type?.kind !== ts.SyntaxKind.StringKeyword
  )
    return;
  const predicate = syncCallback(filter.arguments[0]);
  if (!predicate || !predicate.parameters.length) return;
  let check = predicate.body;
  if (!arrays) {
    if (!ts.isPrefixUnaryExpression(check) || check.operator !== ts.SyntaxKind.ExclamationToken) return;
    check = check.operand;
  }
  if (
    !isMemberCall(check) ||
    check.expression.name.text !== 'isArray' ||
    !isUnshadowedGlobal(check.expression.expression, 'Array', checker)
  )
    return;
  const read = check.arguments[0];
  if (
    read &&
    ts.isElementAccessExpression(read) &&
    checker.getSymbolAtLocation(read.expression) === checker.getSymbolAtLocation(options) &&
    checker.getSymbolAtLocation(read.argumentExpression)?.valueDeclaration === predicate.parameters[0]
  )
    return options;
}

function readsStyleAxis(keys: Identifier, axes: CallExpression, checker: CheckerAdapter): boolean {
  const options = styleOptions(keys, true, checker);
  const projection = syncCallback(axes.arguments[0]);
  if (!options || !projection?.parameters.length || !ts.isElementAccessExpression(projection.body)) return false;
  return (
    checker.getSymbolAtLocation(projection.body.expression) === checker.getSymbolAtLocation(options) &&
    checker.getSymbolAtLocation(projection.body.argumentExpression)?.valueDeclaration === projection.parameters[0]
  );
}

function axisProjection(keys: Identifier, input: Identifier, checker: CheckerAdapter): boolean {
  const row = checker.getSymbolAtLocation(input)?.valueDeclaration;
  if (!row || !ts.isParameter(row) || !ts.isArrowFunction(row.parent)) return false;
  const mapping = row.parent.parent;
  if (
    !isMemberCall(mapping) ||
    mapping.expression.name.text !== 'map' ||
    mapping.arguments[0] !== row.parent ||
    !isStandardArrayCall(mapping, checker)
  )
    return false;
  const rows = mapping.expression.expression;
  const product = ts.isIdentifier(rows) && constInitializer(rows, checker);
  if (!product || !ts.isCallExpression(product) || product.arguments.length !== 1) return false;
  const axes = ts.skipOuterExpressions(product.arguments[0]);
  if (!isMemberCall(axes) || axes.expression.name.text !== 'map' || !isStandardArrayCall(axes, checker)) return false;
  const refs = referencesOf(keys, keys.getSourceFile(), checker);
  return (
    refs.length === 2 && refs.some((ref) => ref === axes.expression.expression) && readsStyleAxis(keys, axes, checker)
  );
}

export function styleProjection(
  call: CallExpression,
  input: Expression,
  key: Expression,
  value: Expression,
  checker: CheckerAdapter,
): boolean {
  if (!ts.isIdentifier(input)) return false;
  const callback = syncCallback(call.arguments[0]);
  if (!callback || callback.parameters.length < 2) return false;
  const item = callback.parameters[1];
  if (ts.isElementAccessExpression(key) && ts.isIdentifier(key.expression) && callback.parameters[2]) {
    return (
      checker.getSymbolAtLocation(key.argumentExpression)?.valueDeclaration === callback.parameters[2] &&
      checker.getSymbolAtLocation(value)?.valueDeclaration === item &&
      axisProjection(key.expression, input, checker)
    );
  }
  if (
    !ts.isElementAccessExpression(value) ||
    checker.getSymbolAtLocation(key)?.valueDeclaration !== item ||
    checker.getSymbolAtLocation(value.argumentExpression)?.valueDeclaration !== item
  )
    return false;
  const options = styleOptions(input, false, checker);
  return (
    !!options &&
    checker.getSymbolAtLocation(options) === checker.getSymbolAtLocation(value.expression) &&
    referencesOf(input, input.getSourceFile(), checker).length === 1
  );
}
