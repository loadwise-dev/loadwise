import { ts } from '../../shared/analysis/compiler.js';
import { createIndex, createTable } from '../schema/model.js';
import { mongooseTableOf } from '../schema/mongoose-schema.js';
import { sequelizeTableOf } from '../schema/sequelize-schema.js';
import {
  declaredInPackage,
  decoratorCall,
  decoratorsOf,
  location,
  objectProperty,
  propertyName,
  resolvedSymbol,
  stringValue,
} from '../schema/ts-helpers.js';
import { normalized, objectFields, optionProperty, plainValue, whereFields } from './find-then-create-fields.js';
import { MIKRO_ORM_PACKAGES } from './mikro-orm-packages.js';
import { cacheWithin } from './scoped-caches.js';
import { SEQUELIZE_PACKAGES } from './sequelize-packages.js';
import type { CallExpression, ClassDeclaration, Expression, Node } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';
import type { MethodCall } from '../types/method-call.js';
import type { SchemaTable } from '../types/schema-model.js';
import type { CreationSite, FindCreateLibrary, LookupSite } from './find-then-create-fields.js';

/** The model a call goes through and the arguments that follow the model, when it names one. */
interface ModelTarget {
  library: FindCreateLibrary;
  model: string;
  table: SchemaTable | undefined;
  args: Expression[];
}

// Query modifiers a Mongoose lookup may chain before it is awaited.
const mongooseChain = new Set(['lean', 'exec', 'select', 'session']);
const lookupMethods: Record<string, ReadonlySet<string>> = {
  sequelize: new Set(['findOne']),
  mongoose: new Set(['findOne', 'exists']),
  mongodb: new Set(['findOne']),
  'mikro-orm': new Set(['findOne']),
};
const createMethods: Record<string, ReadonlySet<string>> = {
  sequelize: new Set(['create']),
  mongoose: new Set(['create']),
  mongodb: new Set(['insertOne']),
  'mikro-orm': new Set(['create', 'insert']),
};
const mikroTablesByChecker = new WeakMap<CheckerAdapter, WeakMap<ClassDeclaration, SchemaTable | undefined>>();

function mikroDecorator(node: Node, checker: CheckerAdapter, name: string) {
  return decoratorsOf(node)
    .map(decoratorCall)
    .find((decorator) => decorator?.name === name && declaredInPackage(decorator.callee, checker, MIKRO_ORM_PACKAGES));
}

// `@Unique({ properties: ['a', 'b'] })` on the class; undefined when the key is an expression or
// unreadable.
function classUniqueKeys(argument: Expression | undefined): string[] | undefined {
  const properties = objectProperty(argument && ts.skipOuterExpressions(argument), 'properties');
  const single = stringValue(properties);
  if (single) return [single];
  if (!properties || !ts.isArrayLiteralExpression(properties)) return;
  const names = properties.elements.map((element) => stringValue(element));
  return names.every((name): name is string => name !== undefined) ? names : undefined;
}

// Reads one property's unique flags and returns its name when it is part of the primary key.
function readMikroProperty(table: SchemaTable, member: Node, checker: CheckerAdapter): string | undefined {
  if (!ts.isPropertyDeclaration(member)) return;
  const name = propertyName(member);
  if (!name) return;
  const property = mikroDecorator(member, checker, 'Property');
  const optionUnique = objectProperty(property?.args[0] && ts.skipOuterExpressions(property.args[0]), 'unique');
  // Only a literal `true` proves the column unique; a computed flag may be false at runtime.
  if (
    optionUnique &&
    optionUnique.kind !== ts.SyntaxKind.TrueKeyword &&
    optionUnique.kind !== ts.SyntaxKind.FalseKeyword
  )
    table.complete = false;
  if (mikroDecorator(member, checker, 'Unique') || optionUnique?.kind === ts.SyntaxKind.TrueKeyword)
    table.indexes.push(createIndex({ keys: [{ column: name }], unique: true }));
  return mikroDecorator(member, checker, 'PrimaryKey') ? name : undefined;
}

// The unique keys a MikroORM `@Entity()` class declares through `@PrimaryKey`, `@Unique` and
// `@Property({ unique: true })`. A base class or an unreadable `@Unique` leaves it incomplete.
function buildMikroTable(declaration: ClassDeclaration, checker: CheckerAdapter): SchemaTable | undefined {
  if (!declaration.name || !mikroDecorator(declaration, checker, 'Entity')) return;
  const where = location(declaration.name);
  const table = createTable({ name: declaration.name.text, file: where.file, line: where.line, column: where.column });
  table.complete = !declaration.heritageClauses?.length;
  for (const decorator of decoratorsOf(declaration).map(decoratorCall)) {
    if (decorator?.name !== 'Unique' || !declaredInPackage(decorator.callee, checker, MIKRO_ORM_PACKAGES)) continue;
    const keys = classUniqueKeys(decorator.args[0]);
    if (keys) table.indexes.push(createIndex({ keys: keys.map((column) => ({ column })), unique: true }));
    else table.complete = false;
  }
  // Several `@PrimaryKey` properties form one composite key, not one unique key each.
  const primaryKeys = declaration.members
    .map((member) => readMikroProperty(table, member, checker))
    .filter((name): name is string => name !== undefined);
  if (primaryKeys.length > 0)
    table.indexes.push(createIndex({ keys: primaryKeys.map((column) => ({ column })), unique: true, primary: true }));
  return table;
}

function mikroTableOf(entity: Expression, checker: CheckerAdapter): SchemaTable | undefined {
  const declaration = resolvedSymbol(entity, checker)?.declarations?.find(ts.isClassDeclaration);
  if (!declaration) return;
  // The decorators resolve through imports, which can change while this class's file does not.
  const mikroTables = cacheWithin(mikroTablesByChecker, checker);
  if (!mikroTables.has(declaration)) mikroTables.set(declaration, buildMikroTable(declaration, checker));
  return mikroTables.get(declaration);
}

// `em.findOne(User, where)` names the entity first; `repo.findOne(where)` leaves it to the
// repository, which the receiver text stands for.
function mikroTarget(call: MethodCall, checker: CheckerAdapter): ModelTarget | undefined {
  const args = [...call.arguments];
  const [first] = args;
  const namesEntity = first !== undefined && !ts.isObjectLiteralExpression(ts.skipOuterExpressions(first));
  if (!namesEntity)
    return { library: 'mikro-orm', model: normalized(call.expression.expression), table: undefined, args };
  args.shift();
  const table = mikroTableOf(first, checker);
  return { library: 'mikro-orm', model: table?.name ?? normalized(first), table, args };
}

function modelTarget(call: MethodCall, checker: CheckerAdapter): ModelTarget | undefined {
  const access = call.expression;
  const receiver = access.expression;
  const args = [...call.arguments];
  if (declaredInPackage(access, checker, SEQUELIZE_PACKAGES)) {
    const table = sequelizeTableOf(receiver, checker);
    return { library: 'sequelize', model: table?.name ?? normalized(receiver), table, args };
  }
  if (declaredInPackage(access, checker, ['mongoose'])) {
    const table = mongooseTableOf(receiver, checker);
    return { library: 'mongoose', model: table?.name ?? normalized(receiver), table, args };
  }
  if (declaredInPackage(access, checker, ['mongodb']))
    return { library: 'mongodb', model: normalized(receiver), table: undefined, args };
  if (declaredInPackage(access, checker, MIKRO_ORM_PACKAGES)) return mikroTarget(call, checker);
}

const isMethodCall = (call: CallExpression): call is MethodCall => ts.isPropertyAccessExpression(call.expression);

// `User.findOne(filter).lean()`: the awaited end of the chain stands for the lookup.
function mongooseChainEnd(call: CallExpression): CallExpression {
  let current = call;
  while (
    ts.isPropertyAccessExpression(current.parent) &&
    mongooseChain.has(current.parent.name.text) &&
    ts.isCallExpression(current.parent.parent)
  )
    current = current.parent.parent;
  return current;
}

// The equality filter of a lookup; Sequelize nests it under `where` and a `lock` option (other than
// `lock: false`) already serializes the pair.
function lookupFilter(target: ModelTarget, checker: CheckerAdapter) {
  const [first] = target.args;
  if (target.library !== 'sequelize') return whereFields(first && ts.skipOuterExpressions(first), checker);
  const lock = optionProperty(first, 'lock');
  if (lock && lock.kind !== ts.SyntaxKind.FalseKeyword) return;
  return whereFields(optionProperty(first, 'where'), checker);
}

/** A Sequelize, Mongoose, MongoDB driver or MikroORM `findOne` by equality on literal fields. */
function modelLookupOf(call: CallExpression, checker: CheckerAdapter): LookupSite | undefined {
  if (!isMethodCall(call)) return;
  const method = call.expression.name.text;
  if (!Object.values(lookupMethods).some((methods) => methods.has(method))) return;
  const target = modelTarget(call, checker);
  if (!target || !lookupMethods[target.library].has(method)) return;
  const fields = lookupFilter(target, checker);
  if (!fields) return;
  const { library, model, table } = target;
  const lookupCall = library === 'mongoose' ? mongooseChainEnd(call) : call;
  return { library, model: `${library}:${model}`, table, call: lookupCall, method, fields };
}

/** A Sequelize or Mongoose `create`, a driver `insertOne` or a MikroORM `create`/`insert` of a literal. */
function modelCreationOf(call: CallExpression, checker: CheckerAdapter): CreationSite | undefined {
  if (!isMethodCall(call)) return;
  const access = call.expression;
  const method = access.name.text;
  if (!Object.values(createMethods).some((methods) => methods.has(method))) return;
  const target = modelTarget(call, checker);
  if (!target || !createMethods[target.library].has(method)) return;
  // MikroORM `create(Entity, data, { persist: false })` builds a detached entity and writes nothing.
  const persist = target.library === 'mikro-orm' ? optionProperty(target.args[1], 'persist') : undefined;
  if (persist?.kind === ts.SyntaxKind.FalseKeyword) return;
  const literal = target.args[0] && ts.skipOuterExpressions(target.args[0]);
  const fields = objectFields(literal, plainValue);
  if (!fields) return;
  const { library, model, table } = target;
  return { library, model: `${library}:${model}`, table, node: access.name, method, fields };
}

export { modelLookupOf, modelCreationOf };
