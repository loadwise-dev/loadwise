import { ts } from '../engine/compiler.js';
import { namesIdentity, selectsMongoIdentity } from './mongo-identity.js';
import type { Expression, ObjectLiteralExpression } from 'typescript';
import type { CheckerAdapter, TypeAdapter } from '../../shared/types.js';
import type { FilterTerm, RowSource } from '../types/row-source.js';

export interface ModelUniqueKeys {
  uniqueSets: string[][];
  nonUniqueColumns: Set<string>;
}

// Conventional key names used as a static heuristic.
const keyNames = new Set(['id', '_id']);

const SCALAR_TYPE_FLAGS =
  ts.TypeFlags.StringLike | ts.TypeFlags.NumberLike | ts.TypeFlags.BigIntLike | ts.TypeFlags.BooleanLike;

const SINGLE_VALUE_OBJECT_TYPES = new Set([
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

const OPERATOR_PROPERTIES = ['$in', '$nin', '$ne', '$gt', '$gte', '$lt', '$lte', '$regex', '$exists'];

type PredicateValueKind = 'single' | 'multi' | 'unknown';

function classifyPredicateType(type: TypeAdapter, checker: CheckerAdapter): PredicateValueKind {
  if (type.flags & SCALAR_TYPE_FLAGS) return 'single';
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
  if (symbolName && SINGLE_VALUE_OBJECT_TYPES.has(symbolName)) return 'single';
  if (checker.isArrayType(type) || Boolean(checker.isTupleType?.(type))) return 'multi';
  if (
    type.flags & ts.TypeFlags.Object &&
    (symbolName === '__type' || OPERATOR_PROPERTIES.some((prop) => Boolean(type.getProperty(prop))))
  ) {
    return 'multi';
  }
  return 'unknown';
}

function classifyPredicateValue(expression: Expression, checker: CheckerAdapter): PredicateValueKind {
  const value = ts.skipOuterExpressions(expression);
  if (ts.isObjectLiteralExpression(value) || ts.isArrayLiteralExpression(value)) return 'multi';
  return classifyPredicateType(checker.getTypeAtLocation(value), checker);
}

function objectEqualityKeys(filter: ObjectLiteralExpression, checker: CheckerAdapter): Set<string> | undefined {
  const keys = new Set<string>();
  for (const property of filter.properties) {
    if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return;
    if (ts.isComputedPropertyName(property.name)) return;
    const value = ts.isPropertyAssignment(property) ? property.initializer : property.name;
    const kind = classifyPredicateValue(value, checker);
    if (kind === 'unknown') return;
    if (kind === 'single') keys.add(property.name.text);
  }
  return keys;
}

function pinsAnyUniqueKey(
  pinnedKeys: Set<string>,
  uniqueSets: string[][],
  nonUniqueColumns: Set<string>,
  allowIdFallback = true,
): boolean {
  if (uniqueSets.some((keySet) => keySet.every((key) => pinnedKeys.has(key)))) return true;
  for (const key of pinnedKeys) {
    if ((key === '_id' || (allowIdFallback && keyNames.has(key))) && !nonUniqueColumns.has(key)) return true;
  }
  return false;
}

function opaqueAlternativesPinKey(
  alternatives: readonly ObjectLiteralExpression[] | undefined,
  keysModel: ModelUniqueKeys,
  checker: CheckerAdapter,
  allowIdFallback: boolean,
): boolean | undefined {
  if (!alternatives) return undefined;
  if (alternatives.length !== 1) {
    return alternatives.some((alt) => !objectEqualityKeys(alt, checker)) ? undefined : false;
  }
  const keys = objectEqualityKeys(alternatives[0], checker);
  if (!keys) return undefined;
  return pinsAnyUniqueKey(keys, keysModel.uniqueSets, keysModel.nonUniqueColumns, allowIdFallback);
}

type FilterCondition = Exclude<FilterTerm, { kind: 'or' }>;

function filterGroups(terms: readonly FilterTerm[]): FilterCondition[][] {
  const groups: FilterCondition[][] = [];
  let group: FilterCondition[] = [];
  for (const term of terms) {
    if (term.kind !== 'or') group.push(term);
    else if (group.length) {
      groups.push(group);
      group = [];
    }
  }
  if (group.length) groups.push(group);
  return groups;
}

function groupPinsKey(
  group: readonly FilterCondition[],
  source: RowSource,
  keysModel: ModelUniqueKeys,
  checker: CheckerAdapter,
): boolean | undefined {
  const mongo = source.library === 'MongoDB' || source.library === 'Mongoose';
  const allowIdFallback = source.library !== 'MongoDB';
  const isMongoose = source.library === 'Mongoose';
  const columnEqualities = new Set<string>();
  for (const term of group) {
    if (term.kind === 'null-predicate') continue;
    if (term.kind === 'opaque') {
      const pinned = opaqueAlternativesPinKey(term.readableAlternatives, keysModel, checker, allowIdFallback);
      if (pinned !== false) return pinned;
      continue;
    }
    if (term.kind === 'object') {
      // `_id: {$in: [...]}` pins a row only while the predicate names one identity.
      if (mongo && namesIdentity(term.node)) {
        return selectsMongoIdentity(term.node, checker, isMongoose);
      }
      const keys = objectEqualityKeys(term.node, checker);
      if (!keys) return undefined;
      if (pinsAnyUniqueKey(keys, keysModel.uniqueSets, keysModel.nonUniqueColumns, allowIdFallback)) return true;
      continue;
    }
    if (term.equality) columnEqualities.add(term.name);
  }
  return pinsAnyUniqueKey(columnEqualities, keysModel.uniqueSets, keysModel.nonUniqueColumns, allowIdFallback);
}

// True when the filter fixes a key column (or full composite key), false when it visibly does not,
// and undefined when the filter cannot be read.
// A visible branch without a key restriction can return multiple rows. When all alternatives
// pin keys, their values might be the same, so do not infer a multi-row read.
export function pinsUniqueKey(source: RowSource, keysModel: ModelUniqueKeys, checker: CheckerAdapter) {
  const groups = filterGroups(source.filters);
  if (!groups.length) return false;
  if (groups.length === 1) return groupPinsKey(groups[0], source, keysModel, checker);
  if (groups.some((group) => groupPinsKey(group, source, keysModel, checker) === false)) return false;
}

function literalEqualityValue(expression: Expression): string | number | boolean | undefined {
  const value = ts.skipOuterExpressions(expression);
  if (ts.isStringLiteralLike(value)) return value.text;
  if (value.kind === ts.SyntaxKind.TrueKeyword) return true;
  if (value.kind === ts.SyntaxKind.FalseKeyword) return false;
  let negative = false;
  let numeric = value;
  if (ts.isPrefixUnaryExpression(numeric) && numeric.operator === ts.SyntaxKind.MinusToken) {
    negative = true;
    numeric = ts.skipOuterExpressions(numeric.operand);
  }
  if (ts.isNumericLiteral(numeric) && Number.isFinite(Number(numeric.text))) {
    const parsed = Number(numeric.text);
    return negative ? -parsed : parsed;
  }
}

function objectFiltersField(
  filter: ObjectLiteralExpression,
  field: string,
  expectedValue: string | number | boolean | undefined,
  checker: CheckerAdapter,
): boolean {
  let matched = false;
  for (const property of filter.properties) {
    if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return true;
    if (ts.isComputedPropertyName(property.name)) return true;
    if (property.name.text !== field) continue;
    const value = ts.isPropertyAssignment(property) ? property.initializer : property.name;
    if (classifyPredicateValue(value, checker) !== 'single') return false;
    const literal = literalEqualityValue(value);
    if (expectedValue !== undefined && literal !== expectedValue) return false;
    matched = true;
  }
  return matched;
}

function termFiltersField(
  term: FilterCondition,
  field: string,
  expectedValue: string | number | boolean | undefined,
  checker: CheckerAdapter,
): boolean {
  if (term.kind === 'column') {
    if (!term.equality || term.name !== field) return false;
    if (expectedValue === undefined) return true;
    return term.value !== undefined && literalEqualityValue(term.value) === expectedValue;
  }
  if (term.kind === 'null-predicate') return false;
  const filters = term.kind === 'object' ? [term.node] : term.readableAlternatives;
  return !filters || filters.every((filter) => objectFiltersField(filter, field, expectedValue, checker));
}

// An unseen predicate may already constrain the field. Visible alternatives can be checked in each branch.
export function filtersField(
  source: RowSource,
  field: string,
  expectedValue: string | number | boolean | undefined,
  checker: CheckerAdapter,
): boolean {
  const groups = filterGroups(source.filters);
  return (
    groups.length > 0 &&
    groups.every((group) => group.some((term) => termFiltersField(term, field, expectedValue, checker)))
  );
}
