// mass-assignment: the written data of query builders and drivers (Drizzle, Knex, Kysely, MikroORM,
// Objection, the MongoDB driver, mysql/mysql2 and postgres.js). Each call is recognised from the
// package its chain starts at, through imports, const initialisers or installed types.
import { ts } from '../../performance/engine/compiler.js';
import { importedFrom } from '../bindings.js';
import { initializerOf } from '../injection/shared.js';
import { unwrapAwaited, objectLiteralOf, findProperty, methodName } from './literals.js';
import type { CallExpression, Expression, TaggedTemplateExpression, TemplateSpan } from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';

type Family = 'drizzle' | 'knex' | 'kysely' | 'mikro-orm' | 'objection' | 'mongodb' | 'mysql' | 'postgres';

// Bounds the const and class aliases followed back to the package a chain starts at.
const maxAliasDepth = 4;
// Argument position of the written data per method.
const knexDataIndex: Record<string, number> = { insert: 0, update: 0, merge: 0 };
const objectionDataIndex: Record<string, number> = {
  insert: 0,
  insertAndFetch: 0,
  patch: 0,
  patchAndFetch: 0,
  update: 0,
  updateAndFetch: 0,
  insertGraph: 0,
  insertGraphAndFetch: 0,
  upsertGraph: 0,
  upsertGraphAndFetch: 0,
  patchAndFetchById: 1,
  updateAndFetchById: 1,
};
const mongodbReplaceIndex: Record<string, number> = { insertOne: 0, replaceOne: 1, findOneAndReplace: 1 };
const mongodbUpdateMethods = new Set(['updateOne', 'updateMany', 'findOneAndUpdate']);
// Update operators whose value is written field by field.
const mongodbSetOperators = ['$set', '$setOnInsert'];
// The builder call that makes `.values()` or `.set()` an insert or update.
const builderStarts: Record<'drizzle' | 'kysely', Record<string, ReadonlySet<string>>> = {
  drizzle: { values: new Set(['insert']), set: new Set(['update']) },
  kysely: { values: new Set(['insertInto', 'replaceInto']), set: new Set(['updateTable']) },
};
const dataMethods = new Set([
  ...Object.keys(knexDataIndex),
  ...Object.keys(objectionDataIndex),
  ...Object.keys(mongodbReplaceIndex),
  ...mongodbUpdateMethods,
  'values',
  'set',
  'create',
  'assign',
  'query',
]);
// mysql and mysql2 expand an object bound to `SET ?` (or `ON DUPLICATE KEY UPDATE ?`) into
// `col = value` pairs for every key it holds.
const mysqlObjectPlaceholder = /\b(?:set|on\s+duplicate\s+key\s+update)\s+\?(?!\?)/gi;
// postgres.js `sql(object)` right after these becomes the column list and values of every key.
const postgresWriteContext = /(?:\binsert\s+into\s+\S+|\bupdate\s+\S+\s+set)\s*$/i;

function familyOf(module: string | undefined): Family | undefined {
  if (!module) return;
  if (module === 'drizzle-orm' || module.startsWith('drizzle-orm/')) return 'drizzle';
  if (module.startsWith('@mikro-orm/')) return 'mikro-orm';
  if (module === 'mysql' || module === 'mysql2' || module.startsWith('mysql2/')) return 'mysql';
  const plain: Record<string, Family> = {
    knex: 'knex',
    kysely: 'kysely',
    objection: 'objection',
    mongodb: 'mongodb',
    postgres: 'postgres',
  };
  return Object.hasOwn(plain, module) ? plain[module] : undefined;
}

// `class User extends Model` with `Model` imported from a package: the package of `User.query()`.
function classBaseModule(identifier: Expression, context: SecurityRuleContext, depth: number): Family | undefined {
  let symbol = context.checker.getSymbolAtLocation(identifier);
  if (symbol && symbol.flags & ts.SymbolFlags.Alias) symbol = context.checker.getAliasedSymbol(symbol);
  const declaration = symbol?.declarations?.find(ts.isClassDeclaration);
  const base = declaration?.heritageClauses?.find((clause) => clause.token === ts.SyntaxKind.ExtendsKeyword)?.types[0];
  return base ? chainFamily(base.expression, context, depth + 1) : undefined;
}

// The library a call chain starts at: `db.insert(t)` after `const db = drizzle(pool)`, or
// `client.db().collection('c')` after `const client = new MongoClient(url)`.
function chainFamily(expression: Expression, context: SecurityRuleContext, depth = 0): Family | undefined {
  if (depth > maxAliasDepth) return;
  let node = unwrapAwaited(expression);
  while (ts.isCallExpression(node) || ts.isNewExpression(node) || ts.isPropertyAccessExpression(node)) {
    if (!ts.isPropertyAccessExpression(node)) {
      const family = familyOf(context.libraryCall(node)?.module);
      if (family) return family;
    }
    node = unwrapAwaited(node.expression);
  }
  if (!ts.isIdentifier(node)) return;
  const initializer = initializerOf(node, context.checker);
  if (initializer) return chainFamily(initializer, context, depth + 1);
  return familyOf(importedFrom(node, context.checker)?.module) ?? classBaseModule(node, context, depth);
}

function receiverOf(call: CallExpression): Expression | undefined {
  const callee = unwrapAwaited(call.expression);
  return ts.isPropertyAccessExpression(callee) ? callee.expression : undefined;
}

function callFamily(call: CallExpression, context: SecurityRuleContext): Family | undefined {
  const receiver = receiverOf(call);
  return familyOf(context.libraryCall(call)?.module) ?? (receiver ? chainFamily(receiver, context) : undefined);
}

function dataAt(call: CallExpression, index: number): Expression[] {
  const argument = call.arguments[index];
  return argument ? [argument] : [];
}

// A method called earlier in the same chain: `insert` in `db.insert(t).values(body)`.
function chainCalls(call: CallExpression, names: ReadonlySet<string>): boolean {
  let node = receiverOf(call);
  while (node && (ts.isCallExpression(node) || ts.isPropertyAccessExpression(node))) {
    if (ts.isCallExpression(node)) {
      const name = methodName(node);
      if (name && names.has(name)) return true;
    }
    node = unwrapAwaited(node.expression);
  }
  return false;
}

function builderData(call: CallExpression, family: 'drizzle' | 'kysely', method: string): Expression[] {
  const starts = builderStarts[family][method];
  return starts && chainCalls(call, starts) ? dataAt(call, 0) : [];
}

// `em.create(Entity, data)` and `repository.create(data)`; `em.assign(entity, data)` and
// `wrap(entity).assign(data)`.
function mikroOrmData(call: CallExpression, method: string, context: SecurityRuleContext): Expression[] {
  const library = context.libraryCall(call);
  if (method === 'create') return dataAt(call, library?.exported?.endsWith('Repository') ? 0 : 1);
  if (method !== 'assign') return [];
  const receiver = unwrapAwaited(receiverOf(call));
  return dataAt(call, receiver && ts.isCallExpression(receiver) ? 0 : 1);
}

// `updateOne(filter, { $set: data })` writes `data`; `updateOne(filter, data)` lets the caller
// choose the operators too.
function mongodbData(call: CallExpression, method: string, context: SecurityRuleContext): Expression[] {
  if (Object.hasOwn(mongodbReplaceIndex, method)) return dataAt(call, mongodbReplaceIndex[method]);
  if (!mongodbUpdateMethods.has(method)) return [];
  const update = objectLiteralOf(call.arguments[1], context.checker);
  if (!update) return dataAt(call, 1);
  return mongodbSetOperators
    .map((operator) => findProperty(update, operator)?.value)
    .filter((value): value is Expression => value !== undefined);
}

// The value positions of the `?` placeholders that bind an object as `col = value` pairs. The driver
// takes one value for each `?` or `??` (identifier) placeholder.
function objectPlaceholderPositions(text: string): number[] {
  const positions: number[] = [];
  for (const match of text.matchAll(mysqlObjectPlaceholder)) {
    const before = text.slice(0, (match.index ?? 0) + match[0].length - 1);
    positions.push((before.match(/\?\??/g) ?? []).length);
  }
  return positions;
}

// `conn.query('INSERT INTO t SET ?', [data])`. Only `query` expands objects (prepared `execute`
// does not), and only literal SQL text is read.
function mysqlData(call: CallExpression, method: string): Expression[] {
  const [text, values] = call.arguments;
  const literal = unwrapAwaited(text);
  if (method !== 'query' || !values || !literal || !ts.isStringLiteralLike(literal)) return [];
  const positions = objectPlaceholderPositions(literal.text);
  const list = unwrapAwaited(values);
  if (!ts.isArrayLiteralExpression(list)) return positions.includes(0) ? [values] : [];
  return positions
    .map((position) => list.elements[position])
    .filter((element): element is Expression => element !== undefined && !ts.isSpreadElement(element));
}

// The template text before `span`, with earlier substitutions stood in for by `x`.
function textBefore(template: TaggedTemplateExpression, span: TemplateSpan): string | undefined {
  if (!ts.isTemplateExpression(template.template)) return;
  const { head, templateSpans } = template.template;
  const index = templateSpans.indexOf(span);
  return (
    head.text +
    templateSpans
      .slice(0, index)
      .map((earlier) => `x${earlier.literal.text}`)
      .join('')
  );
}

// `` sql`insert into t ${sql(data)}` `` or `` sql`update t set ${sql(data)}` ``; naming the
// columns, `sql(data, 'a', 'b')`, limits the write to them.
function postgresData(call: CallExpression, context: SecurityRuleContext): Expression[] {
  if (call.arguments.length !== 1 || !ts.isIdentifier(call.expression)) return [];
  const span = call.parent;
  if (!ts.isTemplateSpan(span) || span.expression !== call) return [];
  const tagged = span.parent.parent;
  if (!ts.isTaggedTemplateExpression(tagged)) return [];
  const before = textBefore(tagged, span);
  if (before === undefined || !postgresWriteContext.test(before)) return [];
  return chainFamily(call.expression, context) === 'postgres' ? dataAt(call, 0) : [];
}

function libraryWrites(call: CallExpression, context: SecurityRuleContext): Expression[] {
  const method = methodName(call);
  if (method === undefined) return postgresData(call, context);
  if (!dataMethods.has(method)) return [];
  const family = callFamily(call, context);
  if (family === 'drizzle' || family === 'kysely') return builderData(call, family, method);
  if (family === 'knex' && Object.hasOwn(knexDataIndex, method)) return dataAt(call, knexDataIndex[method]);
  if (family === 'objection' && Object.hasOwn(objectionDataIndex, method))
    return dataAt(call, objectionDataIndex[method]);
  if (family === 'mikro-orm') return mikroOrmData(call, method, context);
  if (family === 'mongodb') return mongodbData(call, method, context);
  if (family === 'mysql') return mysqlData(call, method);
  return [];
}

export { libraryWrites };
