import { isDefaultLibrary, ts } from '../engine/compiler.js';
import type { Expression } from 'typescript';
import type { CheckerAdapter, TypeAdapter } from '../../shared/types.js';
import type { FilterTerm } from '../types/row-source.js';
import type { SchemaTable } from '../types/schema-model.js';

const ignoredTypeormValues = ts.TypeFlags.Null | ts.TypeFlags.Undefined;
const scalarTypeormValues =
  ts.TypeFlags.StringLike |
  ts.TypeFlags.NumberLike |
  ts.TypeFlags.BooleanLike |
  ts.TypeFlags.BigIntLike |
  ts.TypeFlags.EnumLike;

function isStandardDate(type: TypeAdapter, checker: CheckerAdapter): boolean {
  const symbol = type.getSymbol();
  if (symbol?.name !== 'Date') return false;
  const declarations = symbol.declarations;
  return (
    !!declarations?.length &&
    declarations.every((declaration) => isDefaultLibrary(checker, declaration.getSourceFile()))
  );
}

function isScalarType(type: TypeAdapter, checker: CheckerAdapter): boolean {
  if (type.isUnion()) return (type.types ?? [type]).every((member) => isScalarType(member, checker));
  if (type.flags & ts.TypeFlags.Intersection) {
    return Boolean(type.types?.some((member) => isScalarType(member, checker)));
  }
  return Boolean(type.flags & scalarTypeormValues) || isStandardDate(type, checker);
}

function provesScalar(value: Expression, checker: CheckerAdapter): boolean {
  return isScalarType(checker.getTypeAtLocation(value), checker);
}

function indexKeyProperties(table: SchemaTable, column: string | undefined): string[] {
  if (!column) return [];
  const direct = table.columns.get(column);
  if (direct) {
    return direct.foreignKey?.property ? [direct.name, direct.foreignKey.property] : [direct.name];
  }
  for (const candidate of table.columns.values()) {
    if (candidate.dbName !== column) continue;
    return candidate.foreignKey?.property ? [candidate.name, candidate.foreignKey.property] : [candidate.name];
  }
  return [];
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
    const components = index.keys.map(({ column }) => {
      for (const property of indexKeyProperties(table, column)) {
        if (values.has(property)) return values.get(property);
      }
      return undefined;
    });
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
