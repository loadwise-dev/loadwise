// list-query-overfetch for Sequelize: `findAll` / `findAndCountAll` without `attributes` on a model
// with JSON, BLOB or TEXT columns.
import { ts } from '../engine/compiler.js';
import { unwrapExpression as unwrap } from '../../shared/analysis/ast-semantics.js';
import { sequelizeTableOf } from '../schema/sequelize-schema.js';
import { declaredInPackage, objectProperty, propertyName } from '../schema/ts-helpers.js';
import type { CallExpression, Expression, PropertyAccessExpression } from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';

const RULE_ID = 'list-query-overfetch';
// A small page of wide rows is cheap enough that the projection advice is not worth the noise.
const SMALL_PAGE_ROWS = 100;
const LIST_METHODS = new Set(['findAll', 'findAndCountAll']);
const SEQUELIZE_PACKAGES = ['sequelize', 'sequelize-typescript', '@sequelize/core'];
const WIDE_TYPES = new Set(['json', 'jsonb', 'blob', 'text']);

// `attributes: { exclude: ['body'] }` -> the excluded names, or undefined for any other shape, which
// is a projection or cannot be read.
function excludedColumns(attributes: Expression): Set<string> | undefined {
  if (!ts.isObjectLiteralExpression(attributes) || attributes.properties.length !== 1) return;
  const exclude = objectProperty(attributes, 'exclude');
  if (!exclude || !ts.isArrayLiteralExpression(exclude)) return;
  const names = exclude.elements.map((element) => unwrap(element));
  if (!names.every(ts.isStringLiteralLike)) return;
  return new Set(names.map((name) => name.text));
}

// The columns the options leave out when they can be read and leave the rest loaded on a page that
// may be large; undefined for a projection or an unreadable shape (a variable, a spread, a computed
// key, a non-literal limit), which stays quiet.
function columnsLeftOut(options: Expression | undefined): Set<string> | undefined {
  if (!options) return new Set();
  if (!ts.isObjectLiteralExpression(options)) return;
  let excluded = new Set<string>();
  for (const property of options.properties) {
    const name = propertyName(property);
    if (!name) return;
    if (name !== 'attributes' && name !== 'limit') continue;
    if (!ts.isPropertyAssignment(property)) return;
    const value = unwrap(property.initializer);
    if (name === 'attributes') {
      const exclusions = excludedColumns(value);
      if (!exclusions) return;
      excluded = exclusions;
    } else if (!ts.isNumericLiteral(value) || Number(value.text) <= SMALL_PAGE_ROWS) return;
  }
  return excluded;
}

function checkSequelize(call: CallExpression, access: PropertyAccessExpression, context: PerformanceRuleContext): void {
  const method = access.name.text;
  if (!LIST_METHODS.has(method) || !declaredInPackage(access, context.checker, SEQUELIZE_PACKAGES)) return;
  const excluded = columnsLeftOut(unwrap(call.arguments[0]));
  if (!excluded) return;
  const table = sequelizeTableOf(access.expression, context.checker);
  if (!table) return;
  const wide = [...table.columns.values()].filter(
    (column) => column.type && WIDE_TYPES.has(column.type) && !excluded.has(column.name),
  );
  if (!wide.length) return;
  const labels = wide.map((column) => `${column.name} (${column.type})`).join(', ');
  context.report(
    access.name,
    RULE_ID,
    `${method}() has no projection and loads large columns for every row (${labels}). Select only the fields the list needs with \`attributes\` and load details when one row is opened. Ignore if every field is shown.`,
  );
}

export { checkSequelize };
