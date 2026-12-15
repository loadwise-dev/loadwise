// mass-assignment: the written data of query builders and drivers (Drizzle, Knex, Kysely, MikroORM,
// Objection, the MongoDB driver, mysql/mysql2 and postgres.js). Each call is recognised from the
// package its chain starts at, through imports, require() calls, const initialisers or installed
// types.
import { ts } from '../../shared/analysis/compiler.js';
import { tokenizeRange } from '../../performance/sql/mysql-tokens.js';
import { effectiveProperty, importedMember, staticPropertyName } from '../../shared/analysis/ast-semantics.js';
import { importedFrom, isRequireCall, moduleName } from '../bindings.js';
import { initializerOf } from '../injection/shared.js';
import { sqlAndValues, boundList, listBindings } from '../injection/mysql-object-placeholder.js';
import { unwrapAwaited, objectLiteralOf, methodName } from './literals.js';
import type {
  CallExpression,
  Expression,
  ObjectLiteralExpression,
  TaggedTemplateExpression,
  TemplateSpan,
} from 'typescript';
import type { SecurityRuleContext } from '../../shared/types.js';
import type { MysqlToken } from '../../performance/types/mysql-statements.js';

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
const mongodbReplaceIndex: Record<string, number> = {
  insertOne: 0,
  insertMany: 0,
  replaceOne: 1,
  findOneAndReplace: 1,
};
const mongodbUpdateMethods = new Set(['updateOne', 'updateMany', 'findOneAndUpdate']);
// Update operators whose value names the fields it changes, so a request object there picks them.
const mongodbFieldOperators = [
  '$set',
  '$setOnInsert',
  '$inc',
  '$bit',
  '$mul',
  '$min',
  '$max',
  '$unset',
  '$rename',
  '$currentDate',
  '$push',
  '$addToSet',
  '$pull',
  '$pullAll',
  '$pop',
];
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
const mysqlPlaceholderPattern = /\?\??/g;
const mysqlUpsertKeywords = ['ON', 'DUPLICATE', 'KEY', 'UPDATE'];
// postgres.js `sql(object)` right after these becomes the column list and values of every key.
// The table may carry an alias (`update users u set`, `insert into users as u`).
const postgresWriteContext =
  /(?:\binsert\s+into\s+\S+(?:\s+as\s+\w+)?|\bupdate\s+(?:only\s+)?\S+(?:\s+(?:as\s+)?\w+)?\s+set)\s*$/i;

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
    // `require('knex')({ client: 'pg' })`: the CommonJS form of an import.
    if (isRequireCall(node)) return familyOf(moduleName(node.arguments[0].text));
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

// A method called earlier in the same chain: `insert` in `db.insert(t).values(body)`, also when the
// builder was stored first (`const query = db.insert(t); query.values(body)`).
function chainCalls(call: CallExpression, names: ReadonlySet<string>, context: SecurityRuleContext): boolean {
  let node = receiverOf(call);
  for (let aliases = 0; node && aliases <= maxAliasDepth; aliases++) {
    const { found, root } = walkChain(node, names);
    if (found) return true;
    const stored = ts.isIdentifier(root) ? initializerOf(root, context.checker) : undefined;
    node = stored && unwrapAwaited(stored);
  }
  return false;
}

// Walks one call chain down to its root, noting whether it calls one of `names` on the way.
function walkChain(start: Expression, names: ReadonlySet<string>): { found: boolean; root: Expression } {
  let node = start;
  while (ts.isCallExpression(node) || ts.isPropertyAccessExpression(node)) {
    const name = ts.isCallExpression(node) ? methodName(node) : undefined;
    if (name && names.has(name)) return { found: true, root: node };
    node = unwrapAwaited(node.expression);
  }
  return { found: false, root: node };
}

function builderData(
  call: CallExpression,
  family: 'drizzle' | 'kysely',
  method: string,
  context: SecurityRuleContext,
): Expression[] {
  const starts = builderStarts[family][method];
  return starts && chainCalls(call, starts, context) ? dataAt(call, 0) : [];
}

// `em.create(Entity, data)` and `repository.create(data)`; `em.assign(entity, data)` and
// `wrap(entity).assign(data)`.
function mikroOrmData(call: CallExpression, method: string, context: SecurityRuleContext): Expression[] {
  const library = context.libraryCall(call);
  if (method === 'create') return dataAt(call, library?.exported?.endsWith('Repository') ? 0 : 1);
  if (method !== 'assign') return [];
  const receiver = unwrapAwaited(receiverOf(call));
  const stored = receiver && ts.isIdentifier(receiver) ? initializerOf(receiver, context.checker) : receiver;
  const wrapped = stored && unwrapAwaited(stored);
  const factory =
    wrapped && ts.isCallExpression(wrapped) ? importedMember(wrapped.expression, context.checker) : undefined;
  return dataAt(call, factory?.exported === 'wrap' && familyOf(factory.module) === 'mikro-orm' ? 0 : 1);
}

// The written data of an update document literal: the value of each field operator (`$set: data`,
// `$inc: data`) and any object spread into the document, whose keys pick the operators.
function updateDocumentData(update: ObjectLiteralExpression): Expression[] {
  const spreads = update.properties.filter(ts.isSpreadAssignment).map((property) => property.expression);
  const operands = mongodbFieldOperators.flatMap((operator) => {
    const effective = effectiveProperty(update, operator);
    const property =
      effective === 'unknown'
        ? update.properties.findLast((member) => staticPropertyName(member.name) === operator)
        : effective;
    if (!property) return [];
    if (ts.isPropertyAssignment(property)) return [property.initializer];
    return ts.isShorthandPropertyAssignment(property) ? [property.name] : [];
  });
  return [...operands, ...spreads];
}

// `updateOne(filter, { $set: data })` writes `data`; `updateOne(filter, data)` lets the caller
// choose the operators too.
function mongodbData(call: CallExpression, method: string, context: SecurityRuleContext): Expression[] {
  if (Object.hasOwn(mongodbReplaceIndex, method)) return dataAt(call, mongodbReplaceIndex[method]);
  if (!mongodbUpdateMethods.has(method)) return [];
  const update = objectLiteralOf(call.arguments[1], context.checker);
  return update ? updateDocumentData(update) : dataAt(call, 1);
}

function followsMysqlObjectClause(token: MysqlToken, index: number, tokens: MysqlToken[]): boolean {
  if (token.type !== 'punct' || token.value !== '?') return false;
  const previous = tokens[index - 1];
  if (previous?.type !== 'word' || previous.end === token.start) return false;
  if (previous.upper === 'SET') return true;
  const clauseStart = index - mysqlUpsertKeywords.length;
  return (
    clauseStart >= 0 &&
    mysqlUpsertKeywords.every((word, offset) => {
      const keyword = tokens[clauseStart + offset];
      return keyword.type === 'word' && keyword.upper === word;
    })
  );
}

// SQL tokens identify actual clauses. The driver also counts placeholders in quoted strings and
// comments when it formats query bindings, so compute binding positions from the original text.
function objectPlaceholderPositions(text: string): number[] {
  const tokens = tokenizeRange(text, 0, text.length);
  const objectOffsets = new Set(
    tokens.filter((token, index, items) => followsMysqlObjectClause(token, index, items)).map((token) => token.start),
  );
  const positions: number[] = [];
  let position = 0;
  for (const match of text.matchAll(mysqlPlaceholderPattern)) {
    if (match[0] === '?' && objectOffsets.has(match.index)) positions.push(position);
    position += 1;
  }
  return positions;
}

// `conn.query('INSERT INTO t SET ?', [data])` or `conn.query({ sql, values })`. Only `query` expands
// objects (prepared `execute` does not), and only literal SQL text, also held in a `const`, is read.
function mysqlData(call: CallExpression, method: string, context: SecurityRuleContext): Expression[] {
  if (method !== 'query') return [];
  const { sql, values } = sqlAndValues(call, context);
  if (sql === undefined || !values) return [];
  const positions = objectPlaceholderPositions(sql);
  const list = boundList(values, context);
  if (!list) return positions.includes(0) ? [values] : [];
  const bound = listBindings(list, (sql.match(mysqlPlaceholderPattern) ?? []).length);
  return positions.map((position) => bound[position]).filter((element): element is Expression => element !== undefined);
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
  if (family === 'drizzle' || family === 'kysely') return builderData(call, family, method, context);
  if (family === 'knex' && Object.hasOwn(knexDataIndex, method)) return dataAt(call, knexDataIndex[method]);
  if (family === 'objection' && Object.hasOwn(objectionDataIndex, method))
    return dataAt(call, objectionDataIndex[method]);
  if (family === 'mikro-orm') return mikroOrmData(call, method, context);
  if (family === 'mongodb') return mongodbData(call, method, context);
  if (family === 'mysql') return mysqlData(call, method, context);
  return [];
}

export { libraryWrites, updateDocumentData };
