// What the Drizzle and MikroORM checks of list-query-overfetch share.
import { ts } from '../../shared/analysis/compiler.js';
import { createColumn } from '../schema/model.js';
import { awaitedResult, firstElementRead } from '../query-loops/query-results.js';
import { propertyName } from '../schema/ts-helpers.js';
import type { CallExpression, Expression, Node, ObjectLiteralExpression } from 'typescript';
import type { SchemaColumn } from '../types/schema-model.js';

// A list read with no projection: the call that runs it, where to report, and the large columns it
// loads for every row.
interface WideList {
  query: CallExpression;
  node: Node;
  label: string;
  columns: SchemaColumn[];
  fix: string;
}

// A small page of wide rows is cheap enough that the projection advice is not worth the noise. Every
// ORM check of list-query-overfetch uses this threshold.
const SMALL_PAGE_ROWS = 100;

// A limit that is set but not a literal above the threshold: a small page, or one whose size is
// unknown, so precision wins.
function isQuietLimit(limit: Expression | undefined): boolean {
  if (!limit) return false;
  const value = ts.skipOuterExpressions(limit);
  return !ts.isNumericLiteral(value) || Number(value.text) <= SMALL_PAGE_ROWS;
}

// `const [row] = await query` or `(await query)[0]` reads one row, so it is not a list.
function readsOneRow(query: CallExpression): boolean {
  const awaited = awaitedResult(query);
  if (!awaited) return false;
  const declaration = awaited.parent;
  if (ts.isVariableDeclaration(declaration) && ts.isArrayBindingPattern(declaration.name)) return true;
  return !!firstElementRead(awaited);
}

// An option's value: the initializer, or the name of a shorthand `{ limit }`.
function optionValue(options: ObjectLiteralExpression, name: string): Expression | undefined {
  for (const property of options.properties) {
    if (propertyName(property) !== name) continue;
    if (ts.isShorthandPropertyAssignment(property)) return property.name;
    if (ts.isPropertyAssignment(property)) return ts.skipOuterExpressions(property.initializer);
  }
}

function wideColumn(name: string, type: string): SchemaColumn {
  return createColumn({ name, type });
}

export { SMALL_PAGE_ROWS, isQuietLimit, optionValue, readsOneRow, wideColumn };
export type { WideList };
