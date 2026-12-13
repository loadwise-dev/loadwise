import { ts } from '../../shared/analysis/compiler.js';
import { classifyPredicateValue } from './predicate-values.js';
import type { ObjectLiteralExpression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { PredicateValueKind } from './predicate-values.js';
import type { SchemaTable } from '../types/schema-model.js';

// The property names a filter can use for one index column: the relation it belongs to and the
// foreign-key column itself.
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

// A primary or unconditional unique key needs one single-value equality for every constituent.
// A value that can be a list, an object or `undefined` does not pin its column, and a filter this
// reader cannot follow leaves the whole answer open.
export function pinsTypeormKey(
  table: SchemaTable,
  filter: ObjectLiteralExpression,
  checker: CheckerAdapter,
): boolean | undefined {
  const values = new Map<string, PredicateValueKind>();
  for (const property of filter.properties) {
    if (!ts.isPropertyAssignment(property) && !ts.isShorthandPropertyAssignment(property)) return;
    if (ts.isComputedPropertyName(property.name)) return;
    const value = ts.isPropertyAssignment(property) ? property.initializer : property.name;
    // A nested criterion reaches a relation's columns through the related entity, which this reader
    // does not follow.
    if (ts.isObjectLiteralExpression(ts.skipOuterExpressions(value))) return;
    const kind = classifyPredicateValue(value, checker);
    if (kind === 'unknown') return;
    values.set(property.name.text, kind);
  }
  for (const index of table.indexes) {
    if (!index.unique || index.unenforced || index.predicate !== undefined || !index.keys.length) continue;
    const pinned = index.keys.every(({ column }) =>
      indexKeyProperties(table, column).some((property) => values.get(property) === 'single'),
    );
    if (pinned) return true;
  }
  return false;
}
