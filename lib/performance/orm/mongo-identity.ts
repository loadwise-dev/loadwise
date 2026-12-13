import { ts } from '../../shared/analysis/compiler.js';
import { unchangedConstant } from '../collections/collection-bindings.js';
import type { Expression, ObjectLiteralExpression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

// The literal keys of a plain filter object, or undefined when a spread or computed name hides them.
function filterKeys(filter: ObjectLiteralExpression): string[] | undefined {
  const keys: string[] = [];
  for (const property of filter.properties) {
    if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return;
    if (ts.isComputedPropertyName(property.name)) return;
    keys.push(property.name.text);
  }
  return keys;
}

const hexObjectIdPattern = /^[0-9a-f]{24}$/i;

function literalIdentityKey(node: Expression, mongoose: boolean): string | undefined {
  const inner = ts.skipOuterExpressions(node);
  if (ts.isStringLiteral(inner) || ts.isNoSubstitutionTemplateLiteral(inner)) {
    return mongoose && hexObjectIdPattern.test(inner.text) ? `oid:${inner.text.toLowerCase()}` : `s:${inner.text}`;
  }
  if (ts.isNumericLiteral(inner)) return `n:${Number(inner.text)}`;
  if (
    ts.isPrefixUnaryExpression(inner) &&
    inner.operator === ts.SyntaxKind.MinusToken &&
    ts.isNumericLiteral(inner.operand)
  ) {
    return `n:${-Number(inner.operand.text)}`;
  }
  if (ts.isBigIntLiteral(inner)) return `b:${inner.text}`;
  if (inner.kind === ts.SyntaxKind.TrueKeyword) return 'true';
  if (inner.kind === ts.SyntaxKind.FalseKeyword) return 'false';
  if (inner.kind === ts.SyntaxKind.NullKeyword) return 'null';
  return undefined;
}

function isRegexExpression(node: Expression, checker: CheckerAdapter): boolean {
  const inner = ts.skipOuterExpressions(node);
  if (ts.isRegularExpressionLiteral(inner)) return true;
  if (ts.isNewExpression(inner) && ts.isIdentifier(inner.expression) && inner.expression.text === 'RegExp') {
    return true;
  }
  return checker.getTypeAtLocation(inner).getSymbol()?.name === 'RegExp';
}

// A collection can inherit a default collation that the query does not name, and one such as
// `{locale: 'en', strength: 2}` makes `['a', 'A']` one identity. Folding case and diacritics keeps the
// distinctness claim to values that stay apart under any ordinary collation.
function foldedIdentity(key: string): string {
  return key
    .normalize('NFD')
    .replaceAll(/[\u0300-\u036f]/g, '')
    .toLowerCase();
}

// True when the filter names the `_id`, so its identity predicate decides the row count.
function namesIdentity(filter: ObjectLiteralExpression): boolean {
  return filterKeys(filter)?.includes('_id') ?? false;
}

// True when the filter fixes the `_id`, false when it visibly does not, and undefined when the filter
// cannot be read. A membership test pins the identity only while it names one value.
function selectsMongoIdentity(
  filter: ObjectLiteralExpression,
  checker: CheckerAdapter,
  mongoose: boolean,
): boolean | undefined {
  const keys = filterKeys(filter);
  if (!keys) return;
  if (!keys.includes('_id')) return false;
  const identity = filter.properties.findLast(
    (property) => property.name && !ts.isComputedPropertyName(property.name) && property.name.text === '_id',
  );
  if (!identity || !ts.isPropertyAssignment(identity)) return true;
  const value = ts.skipOuterExpressions(identity.initializer);
  if (isRegexExpression(value, checker)) return false;
  // A whole-value membership array is not one identity, even though the driver compares it as a value.
  if (!ts.isObjectLiteralExpression(value)) return !checker.isArrayType(checker.getTypeAtLocation(value));
  const operators = filterKeys(value);
  if (!operators) return;
  if (operators.includes('$eq') || operators.every((key) => !key.startsWith('$'))) return true;
  if (!operators.includes('$in')) return false;
  const hasExcludingSibling = operators.some((key) => key.startsWith('$') && key !== '$in' && key !== '$exists');
  const membership = value.properties.findLast(
    (property) => property.name && !ts.isComputedPropertyName(property.name) && property.name.text === '$in',
  );
  if (!membership || !ts.isPropertyAssignment(membership)) return undefined;
  const rawValues = ts.skipOuterExpressions(membership.initializer);
  const initializer = ts.isIdentifier(rawValues)
    ? unchangedConstant(rawValues, checker)?.binding.initializer
    : rawValues;
  const resolved = initializer && ts.skipOuterExpressions(initializer);
  if (!resolved || !ts.isArrayLiteralExpression(resolved)) return undefined;
  if (resolved.elements.some(ts.isSpreadElement)) return undefined;
  if (resolved.elements.some((element) => isRegexExpression(element, checker))) return false;
  if (resolved.elements.length <= 1) return true;
  const literalKeys = resolved.elements.map((element) => literalIdentityKey(element, mongoose));
  const definedKeys = literalKeys.filter((key): key is string => key !== undefined);
  // Values the collation may fold together do not prove more than one identity.
  if (new Set(definedKeys.map(foldedIdentity)).size > 1) return hasExcludingSibling ? undefined : false;
  if (definedKeys.length < literalKeys.length) return undefined;
  // Identical values name one identity whatever the collation; case or accent variants do not.
  return new Set(definedKeys).size === 1 ? true : undefined;
}

export { namesIdentity, selectsMongoIdentity };
