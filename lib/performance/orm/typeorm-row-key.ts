import { ts } from '../engine/compiler.js';
import type { Expression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { FilterTerm } from '../types/row-source.js';
import type { SchemaTable } from '../types/schema-model.js';

const ignoredTypeormValues = ts.TypeFlags.Null | ts.TypeFlags.Undefined;
const scalarTypeormValues =
  ts.TypeFlags.StringLike | ts.TypeFlags.NumberLike | ts.TypeFlags.BooleanLike | ts.TypeFlags.BigIntLike;

function provesScalar(value: Expression, checker: CheckerAdapter): boolean {
  const type = checker.getTypeAtLocation(value);
  const alternatives = type.isUnion() ? (type.types ?? [type]) : [type];
  return alternatives.every((alternative) => Boolean(alternative.flags & scalarTypeormValues));
}

// A primary or unconditional unique key needs one scalar equality for every constituent.
// A filter operator on a whole key may still select one row, so leave that shape inconclusive.
export function pinsTypeormKey(
  table: SchemaTable,
  filter: FilterTerm | undefined,
  checker: CheckerAdapter,
): boolean | undefined {
  if (!filter) return false;
  if (filter.kind !== 'object') return;
  const values = new Map<string, Expression>();
  for (const property of filter.node.properties) {
    if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return;
    if (ts.isComputedPropertyName(property.name)) return;
    values.set(property.name.text, ts.isPropertyAssignment(property) ? property.initializer : property.name);
  }
  let inconclusive = false;
  for (const index of table.indexes) {
    if (!index.unique || index.predicate !== undefined || !index.keys.length) continue;
    const components = index.keys.map(({ column }) =>
      column && table.columns.has(column) ? values.get(column) : undefined,
    );
    const present = components.filter(
      (value): value is Expression =>
        value !== undefined && !(checker.getTypeAtLocation(value).flags & ignoredTypeormValues),
    );
    if (present.length !== components.length) continue;
    if (present.every((value) => provesScalar(value, checker))) return true;
    inconclusive = true;
  }
  return inconclusive ? undefined : false;
}
