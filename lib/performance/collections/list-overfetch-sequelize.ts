// list-query-overfetch for Sequelize: `findAll` / `findAndCountAll` without `attributes` on a model
// with JSON, BLOB or TEXT columns.
import { ts } from '../engine/compiler.js';
import { unwrapExpression as unwrap } from '../../shared/analysis/ast-semantics.js';
import { sequelizeTableOf } from '../schema/sequelize-schema.js';
import { declaredInPackage, propertyName } from '../schema/ts-helpers.js';
import type { CallExpression, Expression, PropertyAccessExpression } from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';

const RULE_ID = 'list-query-overfetch';
// A small page of wide rows is cheap enough that the projection advice is not worth the noise.
const SMALL_PAGE_ROWS = 100;
const LIST_METHODS = new Set(['findAll', 'findAndCountAll']);
const SEQUELIZE_PACKAGES = ['sequelize', 'sequelize-typescript', '@sequelize/core'];
const WIDE_TYPES = new Set(['json', 'jsonb', 'blob', 'text']);

// Whether the options can be read and leave every column loaded on a page that may be large. An
// unreadable shape (a variable, a spread, a computed key, a non-literal limit) stays quiet.
function loadsAllColumns(options: Expression | undefined): boolean {
  if (!options) return true;
  if (!ts.isObjectLiteralExpression(options)) return false;
  for (const property of options.properties) {
    const name = propertyName(property);
    if (!name) return false;
    if (name === 'attributes') return false;
    if (name !== 'limit') continue;
    if (!ts.isPropertyAssignment(property)) return false;
    const limit = unwrap(property.initializer);
    if (!ts.isNumericLiteral(limit) || Number(limit.text) <= SMALL_PAGE_ROWS) return false;
  }
  return true;
}

function checkSequelize(call: CallExpression, access: PropertyAccessExpression, context: PerformanceRuleContext): void {
  const method = access.name.text;
  if (!LIST_METHODS.has(method) || !declaredInPackage(access, context.checker, SEQUELIZE_PACKAGES)) return;
  if (!loadsAllColumns(unwrap(call.arguments[0]))) return;
  const table = sequelizeTableOf(access.expression, context.checker);
  if (!table) return;
  const wide = [...table.columns.values()].filter((column) => column.type && WIDE_TYPES.has(column.type));
  if (!wide.length) return;
  const labels = wide.map((column) => `${column.name} (${column.type})`).join(', ');
  context.report(
    access.name,
    RULE_ID,
    `${method}() has no projection and loads large columns for every row (${labels}). Select only the fields the list needs with \`attributes\` and load details when one row is opened. Ignore if every field is shown.`,
  );
}

export { checkSequelize };
