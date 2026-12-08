// `nosql-operator-injection` receivers beyond Mongoose and the MongoDB driver: MikroORM entity
// managers and repositories (every driver, SQL included, reads `$ne`, `$gt` and `$or` keys in a
// filter as operators) and TypeORM's `MongoRepository` and `MongoEntityManager`.
import { ts } from '../../performance/engine/compiler.js';
import type { CallExpression, Expression, ObjectLiteralElementLike } from 'typescript';
import { localLiteral } from './shared.js';
import type { SecurityRuleContext } from '../../shared/types.js';

const mikroOrmFilterMethods = new Set([
  'find',
  'findOne',
  'findOneOrFail',
  'findAndCount',
  'findByCursor',
  'count',
  'nativeUpdate',
  'nativeDelete',
]);
const typeormMongoFilterMethods = new Set([
  'find',
  'findBy',
  'findOne',
  'findOneBy',
  'findOneOrFail',
  'findOneByOrFail',
  'findAndCount',
  'findAndCountBy',
  'count',
  'countBy',
  'countDocuments',
  'deleteOne',
  'deleteMany',
  'updateOne',
  'updateMany',
  'findOneAndUpdate',
  'findOneAndDelete',
  'findOneAndReplace',
  'replaceOne',
]);
// These take find options (`{ where }`) as well as a bare filter.
const typeormOptionsMethods = new Set(['find', 'findOne', 'findOneOrFail', 'findAndCount', 'count']);
// Keys that mark the argument as find options rather than a filter.
const typeormFindOptionKeys = new Set([
  'where',
  'select',
  'order',
  'skip',
  'take',
  'relations',
  'cache',
  'withDeleted',
  'loadEagerRelations',
  'transaction',
  'lock',
  'comment',
]);
const typeormMongoTypes = new Set(['MongoRepository', 'MongoEntityManager']);

function receiverOf(call: CallExpression): Expression | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  return ts.isPropertyAccessExpression(callee) ? callee.expression : undefined;
}

// The receiver's class name from its type (`EntityRepository<User>`), or from the import the
// recognition used when types are missing.
function receiverTypeNames(call: CallExpression, context: SecurityRuleContext, exported: string | undefined) {
  const receiver = receiverOf(call);
  const type = receiver && context.checker.getTypeAtLocation(receiver);
  const symbol = type && (type.getSymbol() ?? type.aliasSymbol);
  return [symbol?.name, exported].filter((name): name is string => name !== undefined);
}

// An entity manager takes the entity first (`em.find(User, where)`); a repository takes the filter.
function filterIndex(typeNames: readonly string[], entityManager: RegExp, repository: RegExp) {
  if (typeNames.some((name) => repository.test(name))) return 0;
  if (typeNames.some((name) => entityManager.test(name))) return 1;
}

function mikroOrmFilters(call: CallExpression, method: string, context: SecurityRuleContext) {
  if (!mikroOrmFilterMethods.has(method)) return;
  const library = context.libraryCall(call);
  if (!library?.module?.startsWith('@mikro-orm/')) return;
  const index = filterIndex(receiverTypeNames(call, context, library.exported), /EntityManager$/, /Repository$/);
  if (index === undefined) return;
  const filter = call.arguments[index];
  return filter ? [filter] : [];
}

function optionKey(property: ObjectLiteralElementLike): string | undefined {
  const name = property.name;
  return name && (ts.isIdentifier(name) || ts.isStringLiteralLike(name)) ? name.text : undefined;
}

// `where: [a, b]` matches either filter, so each element is one.
function whereFilters(where: Expression): Expression[] {
  const value = ts.skipOuterExpressions(where);
  return ts.isArrayLiteralExpression(value) ? [...value.elements] : [where];
}

// `find({ where: { email } })` filters with `where` only, so `order` or `take` from the request is
// not a filter; `find({ email })` is the filter itself. Options held in a local `const` count too.
function whereOrFilter(argument: Expression, context: SecurityRuleContext): Expression[] {
  const value = localLiteral(argument, context);
  if (!value) return [argument];
  const isOptions = value.properties.some((property) => typeormFindOptionKeys.has(optionKey(property) ?? ''));
  if (!isOptions) return [argument];
  const where = value.properties.find((property) => optionKey(property) === 'where');
  if (where && ts.isPropertyAssignment(where)) return whereFilters(where.initializer);
  return where && ts.isShorthandPropertyAssignment(where) ? whereFilters(where.name) : [];
}

function typeormMongoFilters(call: CallExpression, method: string, context: SecurityRuleContext) {
  if (!typeormMongoFilterMethods.has(method)) return;
  const library = context.libraryCall(call);
  if (library?.module !== 'typeorm') return;
  const typeNames = receiverTypeNames(call, context, library.exported).filter((name) => typeormMongoTypes.has(name));
  const index = filterIndex(typeNames, /^MongoEntityManager$/, /^MongoRepository$/);
  if (index === undefined) return;
  const filter = call.arguments[index];
  if (!filter) return [];
  return typeormOptionsMethods.has(method) ? whereOrFilter(filter, context) : [filter];
}

// The filter arguments of a MikroORM or TypeORM Mongo call, or undefined for any other receiver.
function ormFilterArguments(call: CallExpression, method: string, context: SecurityRuleContext) {
  return mikroOrmFilters(call, method, context) ?? typeormMongoFilters(call, method, context);
}

export { ormFilterArguments };
