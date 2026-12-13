import { isDefaultLibrary, ts } from '../../shared/analysis/compiler.js';
import type { Expression } from 'typescript';
import type { CheckerAdapter, TypeAdapter } from '../../shared/types.js';

const scalarTypeFlags =
  ts.TypeFlags.StringLike | ts.TypeFlags.NumberLike | ts.TypeFlags.BigIntLike | ts.TypeFlags.BooleanLike;

// Value types that compare as one database value even though TypeScript sees an object.
const singleValueObjectTypes = new Set([
  'ObjectId',
  'UUID',
  'Date',
  'Binary',
  'Decimal128',
  'Long',
  'Int32',
  'Double',
  'Timestamp',
  'BSONRegExp',
  'Buffer',
  'Uint8Array',
]);

const operatorProperties = ['$in', '$nin', '$ne', '$gt', '$gte', '$lt', '$lte', '$regex', '$exists'];

/** How far a filter value is from one column value: `single` pins, `multi` cannot, `unknown` is unread. */
type PredicateValueKind = 'single' | 'multi' | 'unknown';

// An application class may reuse a standard or BSON name; only the standard library `Date` is a date.
function isStandardDate(type: TypeAdapter, checker: CheckerAdapter): boolean {
  const symbol = type.getSymbol();
  if (symbol?.name !== 'Date') return false;
  const declarations = symbol.declarations;
  return (
    !!declarations?.length &&
    declarations.every((declaration) => isDefaultLibrary(checker, declaration.getSourceFile()))
  );
}

function classifyPredicateType(type: TypeAdapter, checker: CheckerAdapter): PredicateValueKind {
  if (type.flags & scalarTypeFlags) return 'single';
  if (type.isUnion() && type.types?.length) {
    const kinds = type.types.map((member) => classifyPredicateType(member, checker));
    if (kinds.every((kind) => kind === 'single')) return 'single';
    if (kinds.some((kind) => kind === 'multi')) return 'multi';
    return 'unknown';
  }
  if (type.flags & ts.TypeFlags.Intersection && type.types?.length) {
    const kinds = type.types.map((member) => classifyPredicateType(member, checker));
    if (kinds.some((kind) => kind === 'single')) return 'single';
    if (kinds.some((kind) => kind === 'multi')) return 'multi';
    return 'unknown';
  }
  if (type.flags & (ts.TypeFlags.Any | ts.TypeFlags.Unknown | ts.TypeFlags.Undefined | ts.TypeFlags.Null)) {
    return 'multi';
  }
  if (type.flags & ts.TypeFlags.TypeParameter) return 'unknown';
  const symbolName = type.getSymbol()?.name ?? type.aliasSymbol?.name;
  if (symbolName === 'Date' && !isStandardDate(type, checker)) return 'unknown';
  if (symbolName && singleValueObjectTypes.has(symbolName)) return 'single';
  if (checker.isArrayType(type) || Boolean(checker.isTupleType?.(type))) return 'multi';
  if (
    type.flags & ts.TypeFlags.Object &&
    (symbolName === '__type' || operatorProperties.some((prop) => Boolean(type.getProperty(prop))))
  ) {
    return 'multi';
  }
  return 'unknown';
}

// The kinds of value a query's filter compares against a column. `undefined` is `multi` because
// TypeORM drops it from a `where`, which leaves every row eligible.
function classifyPredicateValue(expression: Expression, checker: CheckerAdapter): PredicateValueKind {
  const value = ts.skipOuterExpressions(expression);
  if (ts.isObjectLiteralExpression(value) || ts.isArrayLiteralExpression(value)) return 'multi';
  return classifyPredicateType(checker.getTypeAtLocation(value), checker);
}

export { classifyPredicateValue };
export type { PredicateValueKind };
