// The effective `data` and status of an h3 `createError` options object literal: spreads are replayed
// entry by entry, and the last writable definition of each key wins.
import { ts } from '../../performance/engine/compiler.js';
import {
  constInitializer,
  directGetterValue,
  isPrimitiveGetter,
  staticFalsy,
  staticPropertyName,
} from '../../shared/analysis/ast-semantics.js';
import { stableConstValue } from '../../shared/analysis/stable-const-value.js';
import { unwrap } from './literals.js';
import type { Expression, ObjectLiteralElementLike, ObjectLiteralExpression } from 'typescript';
import type { CheckerAdapter, SecurityRuleContext } from '../../shared/types.js';

// h3 serializes `data` only; `cause` stays on the server.
const h3DataProperty = 'data';
const h3ServerOnlyProperty = 'cause';
const h3StatusProperties = ['statusCode', 'status'];
const maxPayloadDepth = 6;

// Reading a local const, a primitive literal, or a direct inline object/array cannot invoke other
// accessors before the copy.
function isReadableSpreadProperty(property: ObjectLiteralElementLike, checker: CheckerAdapter): boolean {
  if (!ts.isGetAccessorDeclaration(property) || isPrimitiveGetter(property)) return true;
  const result = directGetterValue(property);
  const value = result && unwrap(result);
  if (!value) return false;
  if (ts.isIdentifier(value)) return constInitializer(value, checker) !== undefined;
  if (ts.isObjectLiteralExpression(value))
    return value.properties.every((entry) => isReadableSpreadProperty(entry, checker));
  return ts.isArrayLiteralExpression(value);
}

interface CreateErrorProperty {
  property: ObjectLiteralElementLike;
  // Object spread copies own enumerable values through the source accessors into writable data
  // properties, so a spread getter is a data write rather than an accessor on the options object.
  fromSpread: boolean;
}

// The spread's source object literal when every entry is safe to read, so the copy can be replayed entry
// by entry.
function readableSpread(
  property: ObjectLiteralElementLike,
  context: SecurityRuleContext,
  depth: number,
): ObjectLiteralExpression | undefined {
  if (!ts.isSpreadAssignment(property) || depth >= maxPayloadDepth) return;
  const spread = stableConstValue(property.expression, context.checker);
  if (!spread || !ts.isObjectLiteralExpression(spread)) return;
  if (!spread.properties.every((entry) => isReadableSpreadProperty(entry, context.checker))) return;
  return spread;
}

function* createErrorProperties(
  options: ObjectLiteralExpression,
  context: SecurityRuleContext,
  depth = 0,
  visited = new Set<ObjectLiteralExpression>(),
): Generator<CreateErrorProperty> {
  if (visited.has(options)) return;
  visited.add(options);
  try {
    for (const property of options.properties.toReversed()) {
      const spread = readableSpread(property, context, depth);
      if (!spread) {
        yield { property, fromSpread: false };
        continue;
      }
      for (const inner of createErrorProperties(spread, context, depth + 1, visited))
        yield { property: inner.property, fromSpread: true };
    }
  } finally {
    visited.delete(options);
  }
}

function optionValue(property: ObjectLiteralElementLike): Expression | undefined {
  if (ts.isPropertyAssignment(property)) return property.initializer;
  if (ts.isShorthandPropertyAssignment(property)) return property.name;
  return directGetterValue(property);
}

function h3OptionsCanOverwrite(property: ObjectLiteralElementLike, key: string | undefined): boolean {
  return (
    ts.isSpreadAssignment(property) ||
    (key === undefined && !!property.name && ts.isComputedPropertyName(property.name))
  );
}

// A spread and a computed key write data properties, both of which stay writable, so neither can make
// a later `options.data = ...` a no-op. Only a direct accessor under an unresolved computed key could be
// `get data()`/`set data()`, which no assignment can replace; a spread copies the accessor's value into
// a writable data property whatever the source key syntax was.
function h3OptionsCanHideDataAccessor(
  property: ObjectLiteralElementLike,
  key: string | undefined,
  fromSpread: boolean,
): boolean {
  if (fromSpread || key !== undefined || !property.name || !ts.isComputedPropertyName(property.name)) return false;
  return ts.isGetAccessorDeclaration(property) || ts.isSetAccessorDeclaration(property);
}

interface InspectedDataState {
  data: Expression | undefined;
  dataWritable: boolean | undefined;
  dataAccessorOnly: boolean;
}

function inspectDataProperty(
  property: ObjectLiteralElementLike,
  writtenKeys: Set<string>,
  state: InspectedDataState,
  fromSpread: boolean,
): void {
  if (fromSpread) {
    // The spread copies the source value (the getter result, or `undefined` for a bare setter) into a
    // writable data property of the options object.
    writtenKeys.add(h3DataProperty);
    state.dataWritable ??= true;
    if (!state.dataAccessorOnly) state.data = optionValue(property);
    return;
  }
  if (ts.isSetAccessorDeclaration(property)) {
    state.dataWritable ??= false;
    state.dataAccessorOnly = true;
    return;
  }
  writtenKeys.add(h3DataProperty);
  if (ts.isGetAccessorDeclaration(property)) {
    state.dataWritable ??= false;
    state.data = optionValue(property);
    return;
  }
  if (ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property)) {
    if (state.dataAccessorOnly) return;
    state.dataWritable ??= true;
    state.data = optionValue(property);
    return;
  }
  state.dataWritable ??= false;
}

interface OptionInspectionHelpers {
  localConst: (value: Expression, context: SecurityRuleContext) => Expression;
}

interface InspectedCreateErrorOptions {
  data: Expression | undefined;
  dataWritable: boolean;
  statuses: Map<string, Expression | 'unknown'>;
  keyedOptions: Map<string, Expression>;
  unkeyedOptions: Expression[];
}

function inspectCreateErrorOptions(
  options: ObjectLiteralExpression,
  context: SecurityRuleContext,
  helpers: OptionInspectionHelpers,
): InspectedCreateErrorOptions {
  const writtenKeys = new Set<string>();
  const statuses = new Map<string, Expression | 'unknown'>();
  const keyedOptions = new Map<string, Expression>();
  const unkeyedOptions: Expression[] = [];
  const dataState: InspectedDataState = { data: undefined, dataWritable: undefined, dataAccessorOnly: false };
  for (const { property, fromSpread } of createErrorProperties(options, context)) {
    const key = staticPropertyName(property.name, context.checker);
    // An unreadable spread or computed key can override either status alias, but cannot be proven
    // to overwrite an earlier `data` field. Only a direct computed accessor can leave `data` read-only.
    if (h3OptionsCanOverwrite(property, key)) {
      if (h3OptionsCanHideDataAccessor(property, key, fromSpread)) dataState.dataWritable ??= false;
      for (const name of h3StatusProperties.filter((name) => !writtenKeys.has(name))) {
        statuses.set(name, 'unknown');
        writtenKeys.add(name);
      }
    }
    if (key === h3DataProperty && !writtenKeys.has(key)) {
      inspectDataProperty(property, writtenKeys, dataState, fromSpread);
      continue;
    }
    if (key !== undefined) {
      if (writtenKeys.has(key)) continue;
      writtenKeys.add(key);
    }
    const value = optionValue(property);
    if (key !== undefined && h3StatusProperties.includes(key)) {
      const status = value && helpers.localConst(value, context);
      if (!status || !staticFalsy(status, context.checker)) statuses.set(key, status ?? 'unknown');
    } else if (
      key !== h3ServerOnlyProperty &&
      (ts.isPropertyAssignment(property) ||
        ts.isShorthandPropertyAssignment(property) ||
        ts.isGetAccessorDeclaration(property)) &&
      value
    ) {
      if (key !== undefined) keyedOptions.set(key, value);
      else unkeyedOptions.push(value);
    }
  }
  return {
    data: dataState.data,
    dataWritable: dataState.dataWritable ?? true,
    statuses,
    keyedOptions,
    unkeyedOptions,
  };
}

export { inspectCreateErrorOptions, h3DataProperty, h3ServerOnlyProperty, h3StatusProperties };
