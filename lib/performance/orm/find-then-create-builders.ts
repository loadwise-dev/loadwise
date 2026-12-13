import { ts } from '../../shared/analysis/compiler.js';
import { createTable } from '../schema/model.js';
import { declaredInPackage, propertyName, resolvedSymbol, stringValue } from '../schema/ts-helpers.js';
import { normalized, objectFields, plainValue, whereFields } from './find-then-create-fields.js';
import type { CallExpression, Expression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { SchemaTable } from '../types/schema-model.js';
import type { CreationSite, FieldValues, FindCreateLibrary, LookupSite } from './find-then-create-fields.js';

type BuilderLibrary = Extract<FindCreateLibrary, 'knex' | 'kysely' | 'objection'>;

/** What a builder chain reads from: a table name (Knex, Kysely) or a model class (Objection). */
interface ChainSource {
  model: string;
  table: string | undefined;
  fields: FieldValues;
}

// Each library ships under the npm package of the same name.
const builderLibraries: readonly BuilderLibrary[] = ['knex', 'kysely', 'objection'];
const lookupEnds: Record<BuilderLibrary, ReadonlySet<string>> = {
  knex: new Set(['first']),
  kysely: new Set(['executeTakeFirst']),
  objection: new Set(['first', 'findOne']),
};
const knexInserts = new Set(['insert']);
const objectionInserts = new Set(['insert', 'insertAndFetch']);
// Chain steps that do not change which rows the lookup matches.
const passThrough = new Set(['select', 'columns', 'column', 'selectAll', 'limit', 'transacting', 'forUpdate']);
const whereSteps = new Set(['where', 'andWhere']);
const tableSteps = new Set(['from', 'table', 'into']);
// Steps after an insert that settle a duplicate key instead of failing or duplicating.
const conflictSteps = new Set(['onConflict', 'onDuplicateKeyUpdate', 'ignore']);
const plainName = /^[\w.]+$/;

function columnName(argument: Expression | undefined): string | undefined {
  const text = stringValue(argument);
  return text && plainName.test(text) ? text.slice(text.lastIndexOf('.') + 1) : undefined;
}

// `.where({ a, b })`, `.where('a', v)` and `.where('a', '=', v)`; Kysely only has the last form.
function addWhere(
  fields: FieldValues,
  call: CallExpression,
  library: BuilderLibrary,
  checker: CheckerAdapter,
): boolean {
  const args = call.arguments;
  if (args.length === 1 && library !== 'kysely') {
    const object = whereFields(ts.skipOuterExpressions(args[0]), checker);
    if (!object) return false;
    for (const [name, value] of object) fields.set(name.slice(name.lastIndexOf('.') + 1), value);
    return true;
  }
  const column = columnName(args[0]);
  const isPair = args.length === 2 && library !== 'kysely';
  const isEquality = args.length === 3 && stringValue(args[1]) === '=';
  if (!column || !(isPair || isEquality)) return false;
  fields.set(column, normalized(args[args.length - 1]));
  return true;
}

// `static tableName = 'users'` on an Objection model class.
function objectionTableName(model: Expression, checker: CheckerAdapter): string | undefined {
  const declaration = resolvedSymbol(model, checker)?.declarations?.find(ts.isClassDeclaration);
  const member = declaration?.members.find(
    (candidate) =>
      ts.isPropertyDeclaration(candidate) &&
      propertyName(candidate) === 'tableName' &&
      candidate.modifiers?.some((modifier) => modifier.kind === ts.SyntaxKind.StaticKeyword),
  );
  return member && ts.isPropertyDeclaration(member) ? stringValue(member.initializer) : undefined;
}

// Walks a builder chain back to its source: `knex('t')`, `trx('t')`, `knex.from('t')`,
// `db.selectFrom('t')` or `Model.query()`. Any step that is not an equality filter or a plain
// projection makes the chain unknown.
function chainSource(
  receiver: Expression,
  library: BuilderLibrary,
  checker: CheckerAdapter,
  fields: FieldValues = new Map(),
): ChainSource | undefined {
  const current = ts.skipOuterExpressions(receiver);
  if (!ts.isCallExpression(current)) return;
  const callee = current.expression;
  if (!ts.isPropertyAccessExpression(callee)) {
    const table = columnName(current.arguments[0]) && stringValue(current.arguments[0]);
    return library === 'knex' && table && current.arguments.length === 1 ? { model: table, table, fields } : undefined;
  }
  const step = callee.name.text;
  if (library === 'objection' && step === 'query' && ts.isIdentifier(callee.expression))
    return { model: callee.expression.text, table: objectionTableName(callee.expression, checker), fields };
  if (library === 'kysely' && step === 'selectFrom') {
    const table = stringValue(current.arguments[0]);
    return table && plainName.test(table) ? { model: table, table, fields } : undefined;
  }
  if (library === 'knex' && tableSteps.has(step)) {
    const table = stringValue(current.arguments[0]);
    return table && plainName.test(table) ? { model: table, table, fields } : undefined;
  }
  if (whereSteps.has(step)) {
    if (!addWhere(fields, current, library, checker)) return;
  } else if (!passThrough.has(step)) {
    // `this.knex('t')`: a client reached through a property is the source when it takes one table.
    const table = stringValue(current.arguments[0]);
    const isClient = library === 'knex' && current.arguments.length === 1 && !ts.isCallExpression(callee.expression);
    return isClient && table && plainName.test(table) ? { model: table, table, fields } : undefined;
  }
  return chainSource(callee.expression, library, checker, fields);
}

function libraryOf(access: Expression, checker: CheckerAdapter): BuilderLibrary | undefined {
  return builderLibraries.find((library) => declaredInPackage(access, checker, [library]));
}

function tableFor(source: ChainSource, call: CallExpression): SchemaTable | undefined {
  if (!source.table) return;
  const table = createTable({ name: source.table, file: call.getSourceFile().fileName });
  table.orm = 'sql';
  return table;
}

function settlesConflict(call: CallExpression): boolean {
  for (let current: CallExpression = call; ;) {
    const access = current.parent;
    if (!ts.isPropertyAccessExpression(access) || !ts.isCallExpression(access.parent)) return false;
    if (conflictSteps.has(access.name.text)) return true;
    current = access.parent;
  }
}

/** A Knex or Objection `first()`, or a Kysely `executeTakeFirst()`, after equality filters only. */
function builderLookupOf(call: CallExpression, checker: CheckerAdapter): LookupSite | undefined {
  const access = call.expression;
  if (!ts.isPropertyAccessExpression(access)) return;
  const method = access.name.text;
  if (!Object.values(lookupEnds).some((methods) => methods.has(method))) return;
  const library = libraryOf(access, checker);
  if (!library || !lookupEnds[library].has(method)) return;
  const fields: FieldValues = new Map();
  if (method === 'findOne' && !addWhere(fields, call, library, checker)) return;
  const source = chainSource(access.expression, library, checker, fields);
  if (!source || source.fields.size === 0) return;
  return {
    library,
    model: `${library}:${source.model}`,
    table: tableFor(source, call),
    call,
    method,
    fields: source.fields,
  };
}

/** A Knex or Objection `insert({...})`, or a Kysely `insertInto(t).values({...})`, with no conflict clause. */
function builderCreationOf(call: CallExpression, checker: CheckerAdapter): CreationSite | undefined {
  const access = call.expression;
  if (!ts.isPropertyAccessExpression(access) || call.arguments.length !== 1) return;
  const method = access.name.text;
  if (method !== 'values' && !objectionInserts.has(method)) return;
  const library = libraryOf(access, checker);
  if (!library || settlesConflict(call)) return;
  const fields = objectFields(ts.skipOuterExpressions(call.arguments[0]), plainValue);
  if (!fields) return;
  if (library === 'kysely') {
    const into = ts.skipOuterExpressions(access.expression);
    if (method !== 'values' || !ts.isCallExpression(into) || !ts.isPropertyAccessExpression(into.expression)) return;
    if (into.expression.name.text !== 'insertInto') return;
    const table = stringValue(into.arguments[0]);
    if (!table || !plainName.test(table)) return;
    const source = { model: table, table, fields };
    return {
      library,
      model: `kysely:${table}`,
      table: tableFor(source, call),
      node: into.expression.name,
      method: 'insertInto',
      fields,
    };
  }
  const inserts = library === 'knex' ? knexInserts : objectionInserts;
  if (!inserts.has(method)) return;
  const source = chainSource(access.expression, library, checker);
  if (!source || source.fields.size > 0) return;
  return {
    library,
    model: `${library}:${source.model}`,
    table: tableFor(source, call),
    node: access.name,
    method,
    fields,
  };
}

export { builderLookupOf, builderCreationOf };
