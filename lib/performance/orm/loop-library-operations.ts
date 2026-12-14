// Per-item operations of the ORMs and drivers whose loop calls orm-query-in-loop learned after its
// TypeORM, Knex and read paths: Sequelize, Mongoose and MikroORM writes, Kysely write builders,
// Objection query builders, mysql2, the MongoDB driver and postgres.js tagged templates.
import { ts, isDefaultLibrary } from '../../shared/analysis/compiler.js';
import { findRepeatOwner } from '../collections/repeated.js';
import { iteratedCollection } from '../query-loops/service-loop-collections.js';
import { consumesLazyQuery } from '../query-loops/query-results.js';
import { packageOf } from '../schema/ts-helpers.js';
import { methodOwner } from './orm-owners.js';
import type { CallExpression, Expression, Node, PropertyName, TaggedTemplateExpression } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

/** Whether a loop call runs a statement, whether that statement writes, and why it needs review. */
interface LibraryOperation {
  readonly executes: boolean;
  readonly write: boolean;
  readonly reason?: string;
}

// `{ where: { relation: { id: { in: ids } } } }` nests the key list this deep.
const MAX_FILTER_DEPTH = 3;
const listOperators = new Set(['in', '$in']);
const logicalOperators = new Set(['$or', '$and', '$nor', '$not']);

const sequelizeWrites = new Set(['create', 'update', 'destroy', 'upsert', 'save', 'increment', 'decrement']);
// Methods that return a lazy Query run only once awaited or executed; the others start at once.
const mongooseQueryWrites = new Set([
  'updateOne',
  'updateMany',
  'replaceOne',
  'deleteOne',
  'deleteMany',
  'findOneAndUpdate',
  'findByIdAndUpdate',
  'findOneAndDelete',
  'findByIdAndDelete',
  'findOneAndReplace',
]);
const mongooseSaves = new Set(['create', 'save']);
const mongooseListReads = new Set(['find', 'countDocuments', 'distinct']);
const mikroOrmWrites = new Set([
  'insert',
  'nativeInsert',
  'nativeUpdate',
  'nativeDelete',
  'upsert',
  'flush',
  'persistAndFlush',
  'removeAndFlush',
]);
const kyselyWriteBuilders = new Set(['InsertQueryBuilder', 'UpdateQueryBuilder', 'DeleteQueryBuilder']);
const kyselyExecutors = new Set(['execute', 'executeTakeFirst', 'executeTakeFirstOrThrow']);
const objectionWrites = new Set([
  'insert',
  'insertAndFetch',
  'insertGraph',
  'insertGraphAndFetch',
  'upsertGraph',
  'upsertGraphAndFetch',
  'patch',
  'patchAndFetch',
  'patchAndFetchById',
  'update',
  'updateAndFetch',
  'updateAndFetchById',
  'delete',
  'deleteById',
  'relate',
  'unrelate',
  'increment',
  'decrement',
]);
// Objection query builders run when awaited; the outermost consumed step stands for the chain.
const objectionSteps = new Set([
  ...objectionWrites,
  'query',
  '$query',
  'relatedQuery',
  '$relatedQuery',
  'findById',
  'findByIds',
  'findOne',
  'first',
  'where',
  'andWhere',
  'whereIn',
  'select',
  'orderBy',
  'limit',
  'offset',
  'page',
  'resultSize',
  'withGraphFetched',
  'withGraphJoined',
  'joinRelated',
  'throwIfNotFound',
  'returning',
]);
const objectionBatchSteps = new Set(['findByIds', 'whereIn', 'insert', 'insertAndFetch', 'insertGraph', 'upsertGraph']);
const mongoDriverReads = new Set(['findOne', 'countDocuments', 'distinct', 'toArray']);
const mongoDriverWrites = new Set([
  'insertOne',
  'updateOne',
  'updateMany',
  'replaceOne',
  'deleteOne',
  'deleteMany',
  'findOneAndUpdate',
  'findOneAndDelete',
  'findOneAndReplace',
]);
const mysqlMethods = new Set(['query', 'execute']);
const libraryMethodNames: readonly string[] = [
  ...sequelizeWrites,
  ...mongooseQueryWrites,
  ...mongooseSaves,
  ...mikroOrmWrites,
  ...objectionSteps,
  ...mongoDriverReads,
  ...mongoDriverWrites,
  ...mysqlMethods,
];

// A data-modifying `WITH ... UPDATE` writes too.
const writeSql = /^\s*(?:with\b[\s\S]*?\b)?(?:insert|update|delete|replace|merge|upsert)\b/i;
// Session, transaction and schema commands carry no per-item data, so there is nothing to fold into
// one statement.
const nonBatchableSql =
  /^\s*(?:set|reset|begin|start|commit|end|abort|rollback|savepoint|release|create|drop|alter|truncate|explain|listen|unlisten|notify|lock|unlock|use)\b/i;
// mysql2 `query()` expands an array bound to `IN (?)` into a list and nested arrays bound to
// `VALUES ?` into rows, so one statement already covers many items; prepared `execute()` does not.
const mysqlListPlaceholder = /\bin\s*\(\s*\?\s*\)|\bvalues\s*\?/i;
// The SQL right before an interpolated array that makes it a key list.
const listOperand = /\b(?:any|all)\s*\(\s*$/i;
const SAVE_MIDDLEWARE_REASON =
  'Mongoose `create()` and `save()` run save middleware, validation and defaults for each document; `insertMany()` and `bulkWrite()` skip save middleware, so check the hooks before batching.';

function isArrayType(node: Node, checker: CheckerAdapter) {
  const symbol = checker.getTypeAtLocation(node).getSymbol();
  return (
    (symbol?.name === 'Array' || symbol?.name === 'ReadonlyArray') &&
    !!symbol.declarations?.some((declaration) => isDefaultLibrary(checker, declaration.getSourceFile()))
  );
}

// A filter that already names a list of keys, such as one chunk of ids. `anyArray` is for ORMs that
// read any array value as `IN` (MikroORM, Sequelize); others spell it `in` or `$in`.
function hasKeyList(expression: Expression, anyArray: boolean, checker: CheckerAdapter, depth = 0): boolean {
  const value = ts.skipOuterExpressions(expression);
  if (depth > MAX_FILTER_DEPTH || !ts.isObjectLiteralExpression(value)) return false;
  return value.properties.some((property) => {
    if (!ts.isPropertyAssignment(property)) return false;
    if (isLogicalOperator(property.name)) {
      return logicalClauses(property.initializer).some((clause) => hasKeyList(clause, anyArray, checker, depth + 1));
    }
    return (
      ((anyArray || (!ts.isComputedPropertyName(property.name) && listOperators.has(property.name.text))) &&
        isArrayType(property.initializer, checker)) ||
      hasKeyList(property.initializer, anyArray, checker, depth + 1)
    );
  });
}

// `$and: [{ id: { $in: chunk } }]` still names a batch inside one of its clauses; `$not` takes one clause.
function logicalClauses(initializer: Expression): readonly Expression[] {
  const value = ts.skipOuterExpressions(initializer);
  if (!ts.isArrayLiteralExpression(value)) return [value];
  return value.elements.filter((element) => !ts.isSpreadElement(element));
}

// `$or: [...]` and `[Op.or]: [...]` list alternative predicates, not keys.
function isLogicalOperator(name: PropertyName): boolean {
  if (ts.isComputedPropertyName(name)) {
    const operator = ts.skipOuterExpressions(name.expression);
    return ts.isPropertyAccessExpression(operator) && logicalOperators.has(`$${operator.name.text}`);
  }
  return (ts.isIdentifier(name) || ts.isStringLiteral(name)) && logicalOperators.has(name.text);
}

function propertyValue(expression: Expression | undefined, name: string): Expression | undefined {
  const value = expression && ts.skipOuterExpressions(expression);
  if (!value || !ts.isObjectLiteralExpression(value)) return;
  const property = value.properties.find(
    (candidate) =>
      ts.isPropertyAssignment(candidate) && !ts.isComputedPropertyName(candidate.name) && candidate.name.text === name,
  );
  return property && ts.isPropertyAssignment(property) ? property.initializer : undefined;
}

// The receivers of a builder chain, outermost first: `values()` and `execute()` for
// `db.insertInto(t).values(rows).execute()`.
function chainCalls(call: CallExpression): CallExpression[] {
  const calls: CallExpression[] = [];
  for (let current: Expression = call; ts.isCallExpression(current);) {
    calls.push(current);
    if (!ts.isPropertyAccessExpression(current.expression)) break;
    current = ts.skipOuterExpressions(current.expression.expression);
  }
  return calls;
}

function stepName(call: CallExpression): string | undefined {
  return ts.isPropertyAccessExpression(call.expression) ? call.expression.name.text : undefined;
}

function declaringTypeName(call: CallExpression, checker: CheckerAdapter): string | undefined {
  if (!ts.isPropertyAccessExpression(call.expression)) return;
  const owner = checker.getSymbolAtLocation(call.expression.name)?.declarations?.[0]?.parent;
  if (owner && (ts.isClassDeclaration(owner) || ts.isInterfaceDeclaration(owner))) return owner.name?.text;
}

function leadingSqlText(argument: Expression | undefined): string | undefined {
  let leading = argument && ts.skipOuterExpressions(argument);
  while (leading && ts.isBinaryExpression(leading) && leading.operatorToken.kind === ts.SyntaxKind.PlusToken)
    leading = ts.skipOuterExpressions(leading.left);
  if (!leading) return;
  if (ts.isTemplateExpression(leading)) return leading.head.text;
  if (ts.isStringLiteralLike(leading)) return leading.text;
  // mysql2 also takes `{ sql, values }`.
  const sql = propertyValue(leading, 'sql');
  return sql && ts.isStringLiteralLike(sql) ? sql.text : undefined;
}

// `for (const statement of statements) conn.query(statement)`: the SQL text is the item itself, so
// there is no per-item value to fold into one statement.
function runsLoopItemAsSql(argument: Expression | undefined, checker: CheckerAdapter) {
  const value = argument && ts.skipOuterExpressions(argument);
  if (!value || !ts.isIdentifier(value)) return false;
  const declaration = checker.getSymbolAtLocation(value)?.valueDeclaration;
  return (
    !!declaration &&
    ts.isVariableDeclaration(declaration) &&
    ts.isVariableDeclarationList(declaration.parent) &&
    ts.isForOfStatement(declaration.parent.parent)
  );
}

// Raw drivers carry no schema, so only loops over a collection count; `while` loops that page with a
// cursor stay quiet.
function iteratesCollection(node: Node, checker: CheckerAdapter) {
  const owner = findRepeatOwner(node, checker);
  return !!owner && iteratedCollection(owner) !== undefined;
}

// A Sequelize `where` that already holds a list of keys (an array value or `[Op.in]`) covers a chunk.
function sequelizeWhereHasKeys(call: CallExpression, checker: CheckerAdapter): boolean {
  return call.arguments.some((argument) => {
    const where = propertyValue(argument, 'where');
    return !!where && hasKeyList(where, true, checker);
  });
}

// A Mongoose `find`, `countDocuments` or `distinct` whose filter already names a `$in` list, even
// behind modifiers such as `lean()` or `exec()`.
function mongooseReadHasKeys(call: CallExpression, checker: CheckerAdapter): boolean {
  const read = chainCalls(call).find((step) => mongooseListReads.has(stepName(step) ?? ''));
  const filter = read && (stepName(read) === 'distinct' ? read.arguments[1] : read.arguments[0]);
  return !!filter && hasKeyList(filter, false, checker);
}

function sequelizeWrite(call: CallExpression, name: string, checker: CheckerAdapter): LibraryOperation | undefined {
  if (!sequelizeWrites.has(name)) return;
  return { executes: !sequelizeWhereHasKeys(call, checker), write: true };
}

function batchedMongooseWrite(call: CallExpression, name: string, checker: CheckerAdapter): boolean {
  // `updateOne` and `deleteOne` change one document even with a `$in` filter; only `*Many` batches.
  return name.endsWith('Many') && !!call.arguments[0] && hasKeyList(call.arguments[0], false, checker);
}

function chainedMongooseWrite(call: CallExpression, checker: CheckerAdapter) {
  for (const step of chainCalls(call)) {
    const name = stepName(step);
    if (!name || !mongooseQueryWrites.has(name) || !ts.isPropertyAccessExpression(step.expression)) continue;
    if (methodOwner(step.expression.name, checker) === 'Mongoose Model')
      return { name, writeCall: step, executes: !batchedMongooseWrite(step, name, checker) };
  }
}

function mongooseWrite(
  call: CallExpression,
  name: string,
  owner: string,
  checker: CheckerAdapter,
): LibraryOperation | undefined {
  if (mongooseSaves.has(name) && (owner === 'Mongoose Document' || (owner === 'Mongoose Model' && name === 'create')))
    return { executes: true, write: true, reason: SAVE_MIDDLEWARE_REASON };
  if (owner !== 'Mongoose Model' || !mongooseQueryWrites.has(name)) return;
  const batched = batchedMongooseWrite(call, name, checker);
  return { executes: !batched && consumesLazyQuery(call, checker), write: true };
}

function mikroOrmWrite(call: CallExpression, name: string, checker: CheckerAdapter): LibraryOperation | undefined {
  if (!mikroOrmWrites.has(name)) return;
  // `em.nativeUpdate(Entity, where, data)` and `repository.nativeUpdate(where, data)` (and
  // `nativeDelete`) read an array value as `$in`; a repository call starts with the filter object.
  const [first, second] = call.arguments;
  const filterFirst = !!first && ts.isObjectLiteralExpression(ts.skipOuterExpressions(first));
  const where = name === 'nativeUpdate' || name === 'nativeDelete' ? (filterFirst ? first : second) : undefined;
  return { executes: !where || !hasKeyList(where, true, checker), write: true };
}

function kyselyWrite(call: CallExpression, name: string, checker: CheckerAdapter): LibraryOperation | undefined {
  if (!kyselyExecutors.has(name) || !kyselyWriteBuilders.has(declaringTypeName(call, checker) ?? '')) return;
  const batched = chainCalls(call).some((step) => {
    const name = stepName(step);
    if (name === 'values') return !!step.arguments[0] && isArrayType(step.arguments[0], checker);
    const operator = step.arguments[1] && ts.skipOuterExpressions(step.arguments[1]);
    return (
      name === 'where' &&
      !!operator &&
      ts.isStringLiteralLike(operator) &&
      operator.text.toLowerCase() === 'in' &&
      !!step.arguments[2] &&
      isArrayType(step.arguments[2], checker)
    );
  });
  return { executes: !batched, write: true };
}

function objectionOperation(call: CallExpression, name: string, checker: CheckerAdapter): LibraryOperation | undefined {
  if (!objectionSteps.has(name) || !consumesLazyQuery(call, checker)) return;
  const steps = chainCalls(call);
  const batched = steps.some((step) => {
    const stepMethod = stepName(step) ?? '';
    if (!objectionBatchSteps.has(stepMethod)) return false;
    const keys = stepMethod === 'whereIn' ? step.arguments[1] : step.arguments[0];
    return !!keys && isArrayType(keys, checker);
  });
  const write = steps.some((step) => objectionWrites.has(stepName(step) ?? ''));
  return { executes: !batched, write };
}

function mysqlOperation(call: CallExpression, name: string, checker: CheckerAdapter): LibraryOperation | undefined {
  if (!mysqlMethods.has(name)) return;
  const [statement] = call.arguments;
  const text = leadingSqlText(statement);
  if (
    (text !== undefined && (nonBatchableSql.test(text) || (name === 'query' && mysqlListPlaceholder.test(text)))) ||
    runsLoopItemAsSql(statement, checker) ||
    !iteratesCollection(call, checker)
  )
    return { executes: false, write: false };
  return { executes: true, write: text !== undefined && writeSql.test(text) };
}

// `find(filter).sort(order).toArray()` reads its filter from the cursor's `find()`, and
// `aggregate([{ $match: filter }, ...]).toArray()` from the leading `$match` stage.
function cursorFilter(call: CallExpression): Expression | undefined {
  const steps = chainCalls(call).filter((step) => step !== call);
  const find = steps.find((step) => stepName(step) === 'find');
  if (find) return find.arguments[0];
  const pipeline = steps.find((step) => stepName(step) === 'aggregate')?.arguments[0];
  const stages = pipeline && ts.skipOuterExpressions(pipeline);
  if (!stages || !ts.isArrayLiteralExpression(stages) || !stages.elements[0]) return;
  return propertyValue(stages.elements[0], '$match');
}

function mongoDriverOperation(
  call: CallExpression,
  name: string,
  checker: CheckerAdapter,
): LibraryOperation | undefined {
  const write = mongoDriverWrites.has(name);
  if (!write && !mongoDriverReads.has(name)) return;
  if (!iteratesCollection(call, checker)) return { executes: false, write };
  const filter = name === 'toArray' ? cursorFilter(call) : name === 'distinct' ? call.arguments[1] : call.arguments[0];
  const batched =
    (name === 'toArray' || name === 'distinct' || name === 'countDocuments' || name.endsWith('Many')) && !!filter;
  return { executes: !(batched && hasKeyList(filter, false, checker)), write };
}

/**
 * The per-item operation a loop call runs for the owners added beyond TypeORM, Knex and the ORM reads,
 * or undefined when the call is not one of them.
 */
function libraryLoopOperation(
  call: CallExpression,
  owner: string | undefined,
  name: string,
  checker: CheckerAdapter,
): LibraryOperation | undefined {
  switch (owner) {
    case 'Sequelize':
      return sequelizeWrite(call, name, checker);
    case 'Mongoose Model':
    case 'Mongoose Document':
      return mongooseWrite(call, name, owner, checker);
    case 'MikroORM':
      return mikroOrmWrite(call, name, checker);
    case 'Kysely':
      return kyselyWrite(call, name, checker);
    case 'Objection':
      return objectionOperation(call, name, checker);
    case 'mysql2':
      return mysqlOperation(call, name, checker);
    case 'MongoDB':
      return mongoDriverOperation(call, name, checker);
  }
}

// Tagged templates of these clients send the statement when awaited; builder tags such as Drizzle's
// `sql` do not.
const executingTagOwners: ReadonlyMap<string, string> = new Map([
  ['postgres', 'postgres.js'],
  ['@vercel/postgres', '@vercel/postgres'],
  ['@neondatabase/serverless', 'Neon'],
]);

interface TaggedLoopQuery {
  readonly owner: string;
  readonly write: boolean;
}

// An awaited `sql\`...\`` of postgres.js (or a client with the same tag API) that runs once per item
// of a collection.
function taggedLoopQuery(node: TaggedTemplateExpression, context: PerformanceRuleContext): TaggedLoopQuery | undefined {
  const { tag, template } = node;
  if (!ts.isIdentifier(tag) && !ts.isPropertyAccessExpression(tag)) return;
  const declarations = context.checker.getTypeAtLocation(tag).getSymbol()?.declarations ?? [];
  const owner = declarations.map((declaration) => executingTagOwners.get(packageOf(declaration) ?? '')).find(Boolean);
  if (!owner || !consumesLazyQuery(node, context.checker) || !iteratesCollection(node, context.checker)) return;
  // The literal parts together, so a `WITH` whose `UPDATE` follows an interpolation still reads as a write.
  const text = ts.isNoSubstitutionTemplateLiteral(template)
    ? template.text
    : [template.head.text, ...template.templateSpans.map((span) => span.literal.text)].join(' ');
  if (nonBatchableSql.test(text)) return;
  // `= any(${ids})`, `in ${sql(ids)}` and `${sql(rows)}` already send every item in one statement; an
  // array for an array column, such as `values (${row.tags})`, does not.
  const spans = ts.isTemplateExpression(template) ? template.templateSpans : [];
  const head = ts.isTemplateExpression(template) ? template.head.text : '';
  const batched = spans.some(({ expression }, index) => {
    const value = ts.skipOuterExpressions(expression);
    const helperArgument =
      owner === 'postgres.js' &&
      ts.isCallExpression(value) &&
      ts.skipOuterExpressions(value.expression).getText() === tag.getText()
        ? value.arguments[0]
        : undefined;
    if (helperArgument) return isArrayType(helperArgument, context.checker);
    const before = index === 0 ? head : spans[index - 1].literal.text;
    return listOperand.test(before) && isArrayType(value, context.checker);
  });
  if (batched) return;
  return { owner, write: writeSql.test(text) };
}

export {
  chainedMongooseWrite,
  hasKeyList,
  isArrayType,
  libraryLoopOperation,
  libraryMethodNames,
  mongooseReadHasKeys,
  sequelizeWhereHasKeys,
  taggedLoopQuery,
};
