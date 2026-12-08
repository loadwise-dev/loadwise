// orm-deep-offset for libraries that take the offset in another place than a same-named chain step:
// Objection `page(n, size)`, MikroORM `limit(n, offset)` and its `offset` option, the MongoDB
// driver's `skip` option, and the `?` placeholders of mysql2 and better-sqlite3 SQL text.
import { ts } from '../engine/compiler.js';
import { unwrapExpression as unwrap } from '../../shared/analysis/ast-semantics.js';
import { declaredInPackage, initializerOf, symbolDeclarations } from '../schema/ts-helpers.js';
import type { CallExpression, Expression, PropertyAccessExpression } from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';

/** The offset itself, or the options object and the option in it that holds the offset. */
type LibraryOffset = { value: Expression | undefined } | { options: Expression | undefined; option: string };

const MIKRO_ORM_BUILDERS = ['@mikro-orm/knex', '@mikro-orm/sql'];
const MIKRO_ORM_CORE = ['@mikro-orm/core'];
const MYSQL2_PACKAGES = ['mysql2'];
const SQLITE_PACKAGES = ['better-sqlite3', '@types/better-sqlite3'];
const SQLITE_READS = new Set(['all', 'iterate']);
const OFFSET_PLACEHOLDER = /\boffset\s+(\?\d*)/i;
// MySQL and SQLite `LIMIT offset, count`.
const LIMIT_PAIR = /\blimit\s+(\?\d*)\s*,\s*\?\d*/i;
// Each placeholder takes one value: `?`, mysql2's identifier `??`, or SQLite's numbered `?2`.
const PLACEHOLDER = /\?\?|\?\d*/g;
// Quoted text, quoted identifiers and comments, whose `?` and keywords are not SQL.
const SQL_NOT_CODE = /'(?:[^'\\]|\\.|'')*'|"(?:[^"\\]|\\.)*"|`[^`]*`|--[^\n]*|\/\*[\s\S]*?\*\//g;
const MIKRO_ORM_READS = new Set(['find', 'findAndCount', 'findAll']);
// `em.find(Entity, where, options)` takes the entity first; a repository starts at `where`.
const MIKRO_ORM_FIRST_ARGUMENT: ReadonlyMap<string, number> = new Map([
  ['EntityManager', 1],
  ['EntityRepository', 0],
]);

// The position of the value the offset's placeholder binds: `?3` names it; a plain `?` is counted
// among the placeholders before it, unless a numbered one there makes the count unreliable.
function offsetPlaceholderIndex(sql: string): number | undefined {
  const text = sql.replaceAll(SQL_NOT_CODE, (skipped) => ' '.repeat(skipped.length));
  const match = OFFSET_PLACEHOLDER.exec(text) ?? LIMIT_PAIR.exec(text);
  if (!match) return;
  const placeholder = match[1];
  if (placeholder.length > 1) return Number(placeholder.slice(1)) - 1;
  const before = text.slice(0, match.index + match[0].indexOf('?')).match(PLACEHOLDER) ?? [];
  if (before.some((earlier) => earlier.length > 1 && earlier !== '??')) return;
  return before.length;
}

function stringText(expression: Expression | undefined): string | undefined {
  const value = unwrap(expression);
  return value && ts.isStringLiteralLike(value) ? value.text : undefined;
}

// `connection.query('... LIMIT ? OFFSET ?', [limit, offset])`.
function mysql2Offset(call: CallExpression, access: PropertyAccessExpression, context: PerformanceRuleContext) {
  if (!declaredInPackage(access, context.checker, MYSQL2_PACKAGES)) return;
  const [text, values] = call.arguments;
  const sql = stringText(text);
  const index = sql === undefined ? undefined : offsetPlaceholderIndex(sql);
  const list = unwrap(values);
  if (index === undefined || !list || !ts.isArrayLiteralExpression(list)) return;
  // A spread moves the later bindings to positions that the text cannot tell.
  if (!list.elements.some(ts.isSpreadElement)) return list.elements[index];
}

// `db.prepare('... LIMIT ? OFFSET ?').all(limit, offset)`, inline or through a `const` statement.
function sqliteOffset(call: CallExpression, access: PropertyAccessExpression, context: PerformanceRuleContext) {
  if (!declaredInPackage(access, context.checker, SQLITE_PACKAGES)) return;
  const statement = unwrap(access.expression);
  const prepare = ts.isIdentifier(statement) ? initializerOf(statement, context.checker) : statement;
  if (!prepare) return;
  if (!ts.isCallExpression(prepare) || !ts.isPropertyAccessExpression(prepare.expression)) return;
  if (prepare.expression.name.text !== 'prepare') return;
  const sql = stringText(prepare.arguments[0]);
  const index = sql === undefined ? undefined : offsetPlaceholderIndex(sql);
  if (index === undefined || call.arguments.some(ts.isSpreadElement)) return;
  return call.arguments[index];
}

function mikroOrmOptions(call: CallExpression, access: PropertyAccessExpression, context: PerformanceRuleContext) {
  const method = access.name.text;
  if (!MIKRO_ORM_READS.has(method) || !declaredInPackage(access, context.checker, MIKRO_ORM_CORE)) return;
  const [declaration] = symbolDeclarations(access, context.checker);
  const owner = declaration?.parent;
  const first = owner && ts.isClassDeclaration(owner) && owner.name && MIKRO_ORM_FIRST_ARGUMENT.get(owner.name.text);
  if (typeof first !== 'number') return;
  // `findAll(options)` has no `where` argument before the options.
  return call.arguments[method === 'findAll' ? first : first + 1];
}

// A spread in the options can replace the offset, so the value is not judged.
function optionsOffset(options: Expression | undefined, option: string): LibraryOffset {
  const literal = unwrap(options);
  const spread = !!literal && ts.isObjectLiteralExpression(literal) && literal.properties.some(ts.isSpreadAssignment);
  return spread ? { value: undefined } : { options, option };
}

function libraryOffset(
  call: CallExpression,
  access: PropertyAccessExpression,
  context: PerformanceRuleContext,
): LibraryOffset | undefined {
  const method = access.name.text;
  const { checker } = context;
  if (method === 'page' && declaredInPackage(access, checker, ['objection'])) return { value: call.arguments[0] };
  if (method === 'limit' && call.arguments.length > 1 && declaredInPackage(access, checker, MIKRO_ORM_BUILDERS))
    return { value: call.arguments[1] };
  if (method === 'query' || method === 'execute') {
    const value = mysql2Offset(call, access, context);
    return value && { value };
  }
  if (SQLITE_READS.has(method)) {
    const value = sqliteOffset(call, access, context);
    return value && { value };
  }
  if (method === 'find' && declaredInPackage(access, checker, ['mongodb']))
    return optionsOffset(call.arguments[1], 'skip');
  const options = mikroOrmOptions(call, access, context);
  return options && optionsOffset(options, 'offset');
}

// Objection's `page(page, pageSize)` skips page * pageSize rows: the factor a literal page number is
// multiplied by. An unknown size counts as 1, so the page number alone is a lower bound.
function pageSizeFactor(call: CallExpression, access: PropertyAccessExpression, context: PerformanceRuleContext) {
  if (access.name.text !== 'page' || !declaredInPackage(access, context.checker, ['objection'])) return 1;
  const size = unwrap(call.arguments[1]);
  return size && ts.isNumericLiteral(size) ? Number(size.text) : 1;
}

export { libraryOffset, pageSizeFactor };
