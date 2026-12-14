// `nosql-operator-injection` receivers beyond Mongoose and the MongoDB driver: MikroORM entity
// managers and repositories (every driver, SQL included, reads `$ne`, `$gt` and `$or` keys in a
// filter as operators) and TypeORM's `MongoRepository` and `MongoEntityManager`.
import { ts } from '../../shared/analysis/compiler.js';
import { effectiveProperty } from '../../shared/analysis/ast-semantics.js';
import type { CallExpression, Expression, ObjectLiteralElementLike } from 'typescript';
import { localLiteral } from './shared.js';
import type { SecurityRuleContext, TypeAdapter } from '../../shared/types.js';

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
// TypeORM checks option value shapes at runtime. An object-valued pagination field, for example,
// is an ordinary document field rather than evidence of find options.
const typeormObjectOption = ts.TypeFlags.Object | ts.TypeFlags.Null;
const typeormOptionShapes = new Map<string, number>([
  ['where', typeormObjectOption],
  ['select', typeormObjectOption],
  ['order', typeormObjectOption],
  ['relations', typeormObjectOption],
  ['join', typeormObjectOption],
  ['cache', typeormObjectOption | ts.TypeFlags.BooleanLike | ts.TypeFlags.NumberLike],
  ['loadRelationIds', typeormObjectOption | ts.TypeFlags.BooleanLike],
  ['lock', typeormObjectOption],
  ['withDeleted', ts.TypeFlags.BooleanLike],
  ['loadEagerRelations', ts.TypeFlags.BooleanLike],
  ['transaction', ts.TypeFlags.BooleanLike],
  ['comment', ts.TypeFlags.StringLike],
  ['relationLoadStrategy', ts.TypeFlags.StringLike],
]);
const typeormPaginationOption = ts.TypeFlags.NumberLike | ts.TypeFlags.StringLike;
const typeormScalarCondition =
  ts.TypeFlags.StringLike | ts.TypeFlags.NumberLike | ts.TypeFlags.BooleanLike | ts.TypeFlags.BigIntLike;
const typeormSingleResultMethods = new Set(['findOne', 'findOneOrFail']);
const typeormMongoTypes = new Set(['MongoRepository', 'MongoEntityManager']);

interface OrmFilterArgument {
  filter: Expression;
  ignoredFields?: ReadonlySet<ObjectLiteralElementLike>;
}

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

function mikroOrmFilters(
  call: CallExpression,
  method: string,
  context: SecurityRuleContext,
): OrmFilterArgument[] | undefined {
  if (!mikroOrmFilterMethods.has(method)) return;
  const library = context.libraryCall(call);
  if (!library?.module?.startsWith('@mikro-orm/')) return;
  const index = filterIndex(receiverTypeNames(call, context, library.exported), /EntityManager$/, /Repository$/);
  if (index === undefined) return;
  const filter = call.arguments[index];
  return filter ? [{ filter }] : [];
}

function optionKey(property: ObjectLiteralElementLike): string | undefined {
  const name = property.name;
  return name && (ts.isIdentifier(name) || ts.isStringLiteralLike(name)) ? name.text : undefined;
}

function matchesOptionShape(type: TypeAdapter, flags: number): boolean {
  if (type.isUnion()) return !!type.types?.every((part) => matchesOptionShape(part, flags));
  if (type.flags & ts.TypeFlags.Intersection) {
    if (type.getCallSignatures().length > 0) return false;
    return (
      !!(flags & typeormObjectOption) &&
      !!type.types?.length &&
      type.types.every((part) => matchesOptionShape(part, typeormObjectOption))
    );
  }
  if (type.flags & (ts.TypeFlags.Any | ts.TypeFlags.Unknown)) return !!(flags & typeormObjectOption);
  if (type.flags & ts.TypeFlags.Object && type.getCallSignatures().length > 0) return false;
  return !!(type.flags & flags);
}

function typeormOptionShape(property: ObjectLiteralElementLike, method: string, context: SecurityRuleContext) {
  const key = optionKey(property);
  if (!key) return;
  const flags =
    (key === 'skip' || key === 'take') && !typeormSingleResultMethods.has(method)
      ? typeormPaginationOption
      : typeormOptionShapes.get(key);
  if (!flags) return;
  const value = ts.isPropertyAssignment(property)
    ? property.initializer
    : ts.isShorthandPropertyAssignment(property)
      ? property.name
      : undefined;
  if (!value) return;
  const type = context.checker.getTypeAtLocation(value);
  if (matchesOptionShape(type, flags)) return 'definite';
  const parts = type.isUnion() ? type.types : undefined;
  const defined = parts?.filter((part) => !(part.flags & ts.TypeFlags.Undefined));
  if (defined?.length && defined.length !== parts?.length && defined.every((part) => matchesOptionShape(part, flags)))
    return 'optional';
  // An object-valued option such as select or order is outside the filter. If the same field is
  // a scalar instead, it supplies an ordinary value. Where is special because it holds the filter.
  if (
    key !== 'where' &&
    flags & typeormObjectOption &&
    defined?.some((part) => matchesOptionShape(part, flags)) &&
    defined.every((part) => matchesOptionShape(part, flags) || !!(part.flags & typeormScalarCondition))
  )
    return 'scalar-or-option';
}

// `find({ where: { email } })` filters with `where` only, so `order` or `take` from the request is
// not a filter; `find({ email })` is the filter itself. Options held in a local `const` count too.
function whereOrFilter(argument: Expression, method: string, context: SecurityRuleContext): OrmFilterArgument[] {
  const value = localLiteral(argument, context);
  if (!value) return [{ filter: argument }];
  const effective = new Map<string | ObjectLiteralElementLike, ObjectLiteralElementLike>();
  for (const property of value.properties) effective.set(optionKey(property) ?? property, property);
  const properties = [...effective.values()];
  const shapes = properties.map((property) => typeormOptionShape(property, method, context));
  // With only optional keys, TypeORM may see a filter when every option is absent. Other fields
  // may still be meaningful in that filter, so only exclude an options-only object.
  const isOptions = shapes.includes('definite') || (shapes.length > 0 && shapes.every((shape) => shape === 'optional'));
  if (!isOptions) {
    const ignored = new Set(value.properties);
    for (const [index, property] of properties.entries())
      if (shapes[index] !== 'scalar-or-option') ignored.delete(property);
    return [{ filter: argument, ignoredFields: ignored.size ? ignored : undefined }];
  }
  const where = effectiveProperty(value, 'where');
  if (where === 'unknown') {
    // Only spreads after the last explicit where can replace that filter.
    const candidates: OrmFilterArgument[] = [];
    for (const property of value.properties) {
      if (ts.isSpreadAssignment(property)) candidates.push({ filter: property.expression });
      else if (
        optionKey(property) === 'where' &&
        (ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property))
      ) {
        candidates.length = 0;
        candidates.push({ filter: ts.isPropertyAssignment(property) ? property.initializer : property.name });
      }
    }
    return candidates;
  }
  // The Mongo driver receives where as one filter document. Only its logical operators introduce branches.
  if (where && ts.isPropertyAssignment(where)) return [{ filter: where.initializer }];
  return where && ts.isShorthandPropertyAssignment(where) ? [{ filter: where.name }] : [];
}

function typeormMongoFilters(
  call: CallExpression,
  method: string,
  context: SecurityRuleContext,
): OrmFilterArgument[] | undefined {
  if (!typeormMongoFilterMethods.has(method)) return;
  const library = context.libraryCall(call);
  if (library?.module !== 'typeorm') return;
  const typeNames = receiverTypeNames(call, context, library.exported).filter((name) => typeormMongoTypes.has(name));
  const index = filterIndex(typeNames, /^MongoEntityManager$/, /^MongoRepository$/);
  if (index === undefined) return;
  const filter = call.arguments[index];
  if (!filter) return [];
  return typeormOptionsMethods.has(method) ? whereOrFilter(filter, method, context) : [{ filter }];
}

// The filter arguments of a MikroORM or TypeORM Mongo call, or undefined for any other receiver.
function ormFilterArguments(call: CallExpression, method: string, context: SecurityRuleContext) {
  return mikroOrmFilters(call, method, context) ?? typeormMongoFilters(call, method, context);
}

export { ormFilterArguments };
