import { ts } from '../../shared/analysis/compiler.js';
import { namesIdentity, selectsMongoIdentity } from './mongo-identity.js';
import { classifyPredicateValue } from './predicate-values.js';
import type { Expression, ObjectLiteralExpression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { FilterTerm, RowSource } from '../types/row-source.js';

export interface ModelUniqueKeys {
  uniqueSets: string[][];
  nonUniqueColumns: Set<string>;
}

// Conventional key names used as a static heuristic.
const keyNames = new Set(['id', '_id']);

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
    if (term.equality && term.value && classifyPredicateValue(term.value, checker) !== 'multi') {
      columnEqualities.add(term.name);
    }
  }
  return pinsAnyUniqueKey(columnEqualities, keysModel.uniqueSets, keysModel.nonUniqueColumns, allowIdFallback);
}

// A compared key value as text: `1` and `1n` name the same key, BigInt literals keep their precision,
// and a fractional number does not pin a distinct integer key.
function integerKeyValue(expression: Expression | undefined): string | undefined {
  const value = expression && ts.skipOuterExpressions(expression);
  if (!value) return;
  const unary =
    ts.isPrefixUnaryExpression(value) &&
    (value.operator === ts.SyntaxKind.MinusToken || value.operator === ts.SyntaxKind.PlusToken)
      ? value
      : undefined;
  const negative = unary?.operator === ts.SyntaxKind.MinusToken;
  const operand = unary ? ts.skipOuterExpressions(unary.operand) : value;
  if (ts.isBigIntLiteral(operand)) {
    const digits = BigInt(operand.text.slice(0, -1).replaceAll('_', ''));
    return (negative ? -digits : digits).toString();
  }
  const literal = literalEqualityValue(unary ? operand : value);
  if (typeof literal !== 'number' || !Number.isSafeInteger(literal)) return;
  return String(negative ? -literal : literal);
}

function integerKeyEquality(
  term: FilterCondition,
  checker: CheckerAdapter,
): { name: string; value: string } | undefined {
  let name: string | undefined;
  let expression: Expression | undefined;
  if (term.kind === 'column') {
    if (!term.equality) return;
    name = term.name;
    expression = term.value;
  } else if (term.kind === 'object') {
    const keys = objectEqualityKeys(term.node, checker);
    const [property] = term.node.properties;
    if (keys?.size !== 1 || !property || !ts.isPropertyAssignment(property)) return;
    [name] = keys;
    expression = property.initializer;
  }
  const value = name === undefined ? undefined : integerKeyValue(expression);
  if (name === undefined || value === undefined) return;
  return { name, value };
}

// The key that simple readable branches compare against distinct integer values, if there is one.
function distinctIntegerKey(
  groups: readonly (readonly FilterCondition[])[],
  checker: CheckerAdapter,
): string | undefined {
  // Other predicates may make a branch contradictory. Compare only a lone equality in each branch,
  // ignoring null tests unless a `whereNull` constrains the same or an unknown column.
  let key: string | undefined;
  const values = new Set<string>();
  for (const group of groups) {
    const nonNullTerms = group.filter((term) => term.kind !== 'null-predicate');
    const entry = nonNullTerms.length === 1 ? integerKeyEquality(nonNullTerms[0], checker) : undefined;
    if (!entry) return;
    if (key === undefined) key = entry.name;
    else if (entry.name !== key) return;
    if (
      group.some(
        (term) =>
          term.kind === 'null-predicate' && !term.notNull && (term.column === undefined || term.column === entry.name),
      )
    ) {
      return;
    }
    values.add(entry.value);
  }
  return values.size > 1 ? key : undefined;
}

// True when the filter fixes a key column (or full composite key), false when it visibly does not,
// and undefined when the filter cannot be read.
// A visible branch without a key restriction can return multiple rows. When all alternatives
// pin keys, a report requires distinct values on the same key in simple readable branches.
export function pinsUniqueKey(source: RowSource, keysModel: ModelUniqueKeys, checker: CheckerAdapter) {
  const groups = filterGroups(source.filters);
  if (!groups.length) return false;
  if (groups.length === 1) return groupPinsKey(groups[0], source, keysModel, checker);
  if (groups.some((group) => groupPinsKey(group, source, keysModel, checker) === false)) return false;
  // Distinct values on one key prove separate rows only while every branch is the whole filter, and
  // a `whereNull` predicate in a branch can narrow that branch when it names the same column.
  if (!source.joined && distinctIntegerKey(groups, checker) !== undefined) return false;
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

function mongoEqualityValue(expression: Expression): string | number | boolean | undefined {
  const direct = literalEqualityValue(expression);
  if (direct !== undefined) return direct;
  const unwrapped = ts.skipOuterExpressions(expression);
  if (!ts.isObjectLiteralExpression(unwrapped)) return;
  // Reject spreads or computed keys because they could override `$eq` at runtime.
  if (
    !unwrapped.properties.every(
      (property) =>
        (ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property)) &&
        !ts.isComputedPropertyName(property.name),
    )
  ) {
    return;
  }
  const eqProperty = unwrapped.properties.findLast(
    (property) =>
      ts.isPropertyAssignment(property) && !ts.isComputedPropertyName(property.name) && property.name.text === '$eq',
  );
  if (eqProperty && ts.isPropertyAssignment(eqProperty)) {
    return literalEqualityValue(eqProperty.initializer);
  }
}

function objectFiltersField(
  filter: ObjectLiteralExpression,
  field: string,
  expectedValue: string | number | boolean | undefined,
  checker: CheckerAdapter,
  mongo: boolean,
): boolean {
  let matched = false;
  for (const property of filter.properties) {
    if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return true;
    if (ts.isComputedPropertyName(property.name)) return true;
    if (property.name.text !== field) continue;
    const value = ts.isPropertyAssignment(property) ? property.initializer : property.name;
    const mongoLiteral = mongo ? mongoEqualityValue(value) : undefined;
    if (mongoLiteral !== undefined) {
      if (expectedValue !== undefined && mongoLiteral !== expectedValue) return false;
      matched = true;
      continue;
    }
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
  mongo: boolean,
): boolean {
  if (term.kind === 'column') {
    if (!term.equality || term.name !== field) return false;
    if (expectedValue === undefined) return true;
    return term.value !== undefined && literalEqualityValue(term.value) === expectedValue;
  }
  if (term.kind === 'null-predicate') return false;
  const filters = term.kind === 'object' ? [term.node] : term.readableAlternatives;
  return !filters || filters.every((filter) => objectFiltersField(filter, field, expectedValue, checker, mongo));
}

// An unseen predicate may already constrain the field. Visible alternatives can be checked in each branch.
export function filtersField(
  source: RowSource,
  field: string,
  expectedValue: string | number | boolean | undefined,
  checker: CheckerAdapter,
): boolean {
  const groups = filterGroups(source.filters);
  const mongo = source.library === 'MongoDB' || source.library === 'Mongoose';
  return (
    groups.length > 0 &&
    groups.every((group) => group.some((term) => termFiltersField(term, field, expectedValue, checker, mongo)))
  );
}
