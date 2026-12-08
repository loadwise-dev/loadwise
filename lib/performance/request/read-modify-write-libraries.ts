// Database read-modify-write shapes, including record reads, writes and transaction evidence.
// The package declaring each method determines the library.
import { ts } from '../engine/compiler.js';
import { constInitializer } from '../../shared/analysis/ast-semantics.js';
import {
  declaredInPackage,
  decoratorCall,
  decoratorsOf,
  objectProperty,
  packageOf,
  symbolDeclarations,
} from '../schema/ts-helpers.js';
import { isTypeormPackage } from '../orm/orm-owners.js';
import { hasTransactionOption, isOptimisticMode } from './read-modify-write-options.js';
import type {
  CallExpression,
  ClassDeclaration,
  Expression,
  Identifier,
  Node,
  PropertyAccessExpression,
  PropertyAssignment,
  ShorthandPropertyAssignment,
} from 'typescript';
import type { CheckerAdapter, TypeAdapter } from '../../shared/types.js';

interface ReadModifyWriteLibrary {
  /** Whether the called method is declared by this library. */
  readonly declares: (callee: PropertyAccessExpression, checker: CheckerAdapter) => boolean;
  /** Calls that resolve to one row, document or entity. */
  readonly readMethods: ReadonlySet<string>;
  /**
   * Calls that write values, with the index of the argument holding them: TypeORM
   * `update(criteria, values)` filters with its first argument and writes its second.
   */
  readonly writeMethods: ReadonlyMap<string, number>;
  /** Calls that write back the entities passed to them (`repository.save(entity)`). */
  readonly entityWriteMethods: ReadonlySet<string>;
  /** Calls that write back every entity the unit of work loaded (`em.flush()`). */
  readonly flushMethods: ReadonlySet<string>;
}

// Chain methods that lock the row read (`.forUpdate()`, Drizzle `.for('update')`, TypeORM
// `.setLock()`) or run it on a transaction (`.transacting(trx)`).
const LOCKING_CHAIN_METHODS = new Set([
  'for',
  'forKeyShare',
  'forNoKeyUpdate',
  'forShare',
  'forUpdate',
  'setLock',
  'transacting',
]);
const DRIZZLE_SELECT_METHODS = new Set(['select', 'selectDistinct']);
// A MikroORM entity with an optimistic version column fails the stale flush instead of losing it.
// TypeORM's `@VersionColumn` only increments on save and never rejects a stale one, so it is not
// listed.
const VERSION_DECORATORS = new Set(['Version']);
const MAX_BASE_TYPE_DEPTH = 4;
const MONGO_SET_OPERATOR = '$set';
// Mongoose `document.updateOne(update)` takes the update first, unlike `Model.updateOne(filter,
// update)`; a MikroORM repository's `nativeUpdate(where, data)` has no entity argument first.
const OWNER_VALUE_INDEXES = [
  { method: 'updateOne', owner: (name: string) => name === 'Document', index: 0 },
  { method: 'nativeUpdate', owner: (name: string) => name.includes('Repository'), index: 1 },
];

function declaredInMatchingPackage(node: Node, checker: CheckerAdapter, matches: (name: string) => boolean): boolean {
  const declarations = symbolDeclarations(node, checker);
  return (
    declarations.length > 0 &&
    declarations.every((declaration) => {
      const packageName = packageOf(declaration);
      return packageName !== undefined && matches(packageName);
    })
  );
}

const inPackages =
  (...packages: string[]) =>
  (callee: PropertyAccessExpression, checker: CheckerAdapter) =>
    declaredInMatchingPackage(callee, checker, (name) => packages.includes(name));

const none: ReadonlySet<string> = new Set();

const DRIZZLE: ReadModifyWriteLibrary = {
  declares: inPackages('drizzle-orm'),
  readMethods: new Set(['findFirst']),
  writeMethods: new Map([['set', 0]]),
  entityWriteMethods: none,
  flushMethods: none,
};

const LIBRARIES: readonly ReadModifyWriteLibrary[] = [
  // Mongoose and Sequelize keep the original lookup, which also recognizes a project model when the
  // types are missing.
  {
    declares: (callee, checker) => declaredInPackage(callee, checker, ['mongoose']),
    readMethods: new Set(['findById', 'findOne', 'findByPk']),
    writeMethods: new Map([
      ['updateOne', 1],
      ['update', 1],
      ['findByIdAndUpdate', 1],
      ['findOneAndUpdate', 1],
    ]),
    entityWriteMethods: none,
    flushMethods: none,
  },
  {
    declares: (callee, checker) => declaredInPackage(callee, checker, ['sequelize']),
    readMethods: new Set(['findById', 'findOne', 'findByPk']),
    writeMethods: new Map([['update', 0]]),
    entityWriteMethods: none,
    flushMethods: none,
  },
  {
    declares: (callee, checker) => declaredInMatchingPackage(callee, checker, isTypeormPackage),
    readMethods: new Set(['findOne', 'findOneBy', 'findOneOrFail', 'findOneByOrFail', 'getOne', 'getOneOrFail']),
    writeMethods: new Map([
      ['update', 1],
      ['save', 0],
      ['set', 0],
    ]),
    entityWriteMethods: new Set(['save']),
    flushMethods: none,
  },
  {
    declares: (callee, checker) => declaredInMatchingPackage(callee, checker, (name) => name.startsWith('@mikro-orm/')),
    readMethods: new Set(['findOne', 'findOneOrFail']),
    writeMethods: new Map([['nativeUpdate', 2]]),
    entityWriteMethods: new Set(['persistAndFlush']),
    flushMethods: new Set(['flush']),
  },
  DRIZZLE,
  {
    declares: inPackages('knex'),
    readMethods: new Set(['first']),
    writeMethods: new Map([['update', 0]]),
    entityWriteMethods: none,
    flushMethods: none,
  },
  {
    declares: inPackages('objection'),
    readMethods: new Set(['findById', 'findOne', 'first']),
    writeMethods: new Map([
      ['patch', 0],
      ['update', 0],
      ['patchAndFetch', 0],
      ['patchAndFetchById', 1],
      ['updateAndFetch', 0],
      ['updateAndFetchById', 1],
    ]),
    entityWriteMethods: none,
    flushMethods: none,
  },
  {
    declares: inPackages('kysely'),
    readMethods: new Set(['executeTakeFirst', 'executeTakeFirstOrThrow']),
    writeMethods: new Map([['set', 0]]),
    entityWriteMethods: none,
    flushMethods: none,
  },
  {
    declares: inPackages('mongodb'),
    readMethods: new Set(['findOne']),
    writeMethods: new Map([
      ['updateOne', 1],
      ['findOneAndUpdate', 1],
    ]),
    entityWriteMethods: none,
    flushMethods: none,
  },
];

function libraryFor(
  callee: PropertyAccessExpression,
  checker: CheckerAdapter,
  methods: (library: ReadModifyWriteLibrary) => { has(name: string): boolean },
): ReadModifyWriteLibrary | undefined {
  const name = callee.name.text;
  return LIBRARIES.find((library) => methods(library).has(name) && library.declares(callee, checker));
}

function propertyAccessCallee(call: CallExpression): PropertyAccessExpression | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  return ts.isPropertyAccessExpression(callee) ? callee : undefined;
}

// Every call of a method chain, outermost first: `a.where().forUpdate().first()` yields `first`,
// `forUpdate`, `where`.
function chainCalls(expression: Expression): CallExpression[] {
  const calls: CallExpression[] = [];
  let current = ts.skipOuterExpressions(expression);
  if (ts.isAwaitExpression(current)) current = ts.skipOuterExpressions(current.expression);
  while (ts.isCallExpression(current)) {
    calls.push(current);
    const callee = propertyAccessCallee(current);
    if (!callee) break;
    current = ts.skipOuterExpressions(callee.expression);
  }
  return calls;
}

function chainLocksOrScopes(calls: readonly CallExpression[], checker: CheckerAdapter): boolean {
  return calls.some((call) => {
    const callee = propertyAccessCallee(call);
    if (!callee || !LOCKING_CHAIN_METHODS.has(callee.name.text)) return false;
    return !(callee.name.text === 'setLock' && isOptimisticMode(call.arguments[0], checker));
  });
}

// `save(wallet)` and `save([wallet, ledger])` both write back the entities they name.
function savedEntityArguments(call: CallExpression): Expression[] {
  return call.arguments.flatMap((argument) => {
    const value = ts.skipOuterExpressions(argument);
    return ts.isArrayLiteralExpression(value)
      ? value.elements.map((element) => ts.skipOuterExpressions(element))
      : [value];
  });
}

// `em.getRepository(Wallet).findOne(...)` reads through the unit of work of `em`.
function managerOf(receiver: Expression): Expression {
  const value = ts.skipOuterExpressions(receiver);
  const callee = ts.isCallExpression(value) ? propertyAccessCallee(value) : undefined;
  return callee?.name.text === 'getRepository' ? ts.skipOuterExpressions(callee.expression) : value;
}

// `const [row] = await db.select().from(accounts).where(...)`: a Drizzle select destructured to its
// first row.
function isDrizzleFirstRow(calls: readonly CallExpression[], checker: CheckerAdapter): boolean {
  return calls.some((call) => {
    const callee = propertyAccessCallee(call);
    return !!callee && DRIZZLE_SELECT_METHODS.has(callee.name.text) && DRIZZLE.declares(callee, checker);
  });
}

/**
 * The library a variable's initializer reads one record through, or undefined when it is not such a
 * read or the chain locks it or runs it on a transaction. `outermost` is the read call after the
 * proxies (`lean`, `exec`, ...) the caller already stepped over.
 */
function readLibrary(
  initializer: Expression,
  outermost: CallExpression,
  destructuredFirst: boolean,
  checker: CheckerAdapter,
): ReadModifyWriteLibrary | undefined {
  const calls = chainCalls(initializer);
  if (chainLocksOrScopes(calls, checker)) return;
  if (destructuredFirst) return isDrizzleFirstRow(calls, checker) ? DRIZZLE : undefined;
  const callee = propertyAccessCallee(outermost);
  return callee && libraryFor(callee, checker, (library) => library.readMethods);
}

// The outermost call of the chain `call` sits in: `update` in `knex(t).update(v).transacting(trx)`
// reaches `transacting`.
function outermostChainCall(call: CallExpression): CallExpression {
  let current = call;
  for (;;) {
    const access = current.parent;
    if (!ts.isPropertyAccessExpression(access) || access.expression !== current) return current;
    const outer = access.parent;
    if (!ts.isCallExpression(outer) || outer.expression !== access) return current;
    current = outer;
  }
}

function writesThroughTransaction(call: CallExpression, checker: CheckerAdapter): boolean {
  return chainLocksOrScopes(chainCalls(outermostChainCall(call)), checker);
}

function ownerName(callee: PropertyAccessExpression, checker: CheckerAdapter): string {
  const owner = symbolDeclarations(callee, checker)[0]?.parent;
  return (owner && (ts.isClassLike(owner) || ts.isInterfaceDeclaration(owner)) && owner.name?.text) || '';
}

// The index of the argument holding the written values, or undefined when `callee` writes none.
function writtenValueIndex(callee: PropertyAccessExpression, checker: CheckerAdapter): number | undefined {
  const method = callee.name.text;
  const index = libraryFor(callee, checker, (library) => library.writeMethods)?.writeMethods.get(method);
  if (index === undefined) return;
  const owner = ownerName(callee, checker);
  return OWNER_VALUE_INDEXES.find((entry) => entry.method === method && entry.owner(owner))?.index ?? index;
}

function isEntityWrite(callee: PropertyAccessExpression, checker: CheckerAdapter): boolean {
  return !!libraryFor(callee, checker, (library) => library.entityWriteMethods);
}

// The library whose unit of work `callee` flushes, writing back every record it loaded.
function flushedLibrary(callee: PropertyAccessExpression, checker: CheckerAdapter): ReadModifyWriteLibrary | undefined {
  return libraryFor(callee, checker, (library) => library.flushMethods);
}

/** A written property: `balance: x` or the shorthand `balance`. */
type WrittenProperty = PropertyAssignment | ShorthandPropertyAssignment;

// `{ balance: x }` and MongoDB's `{ $set: { balance: x } }` both write `balance`.
function writtenProperties(argument: Expression): readonly WrittenProperty[] {
  const literal = ts.skipOuterExpressions(argument);
  if (!ts.isObjectLiteralExpression(literal)) return [];
  return literal.properties.flatMap((property) => {
    if (ts.isShorthandPropertyAssignment(property)) return [property];
    if (!ts.isPropertyAssignment(property)) return [];
    const name = property.name;
    const isSetOperator = (ts.isIdentifier(name) || ts.isStringLiteral(name)) && name.text === MONGO_SET_OPERATOR;
    return isSetOperator ? writtenProperties(property.initializer) : [property];
  });
}

function hasVersionMember(declaration: ClassDeclaration): boolean {
  return declaration.members.some((member) =>
    decoratorsOf(member).some((decorator) => {
      const call = decoratorCall(decorator);
      if (!call) return false;
      if (VERSION_DECORATORS.has(call.name)) return true;
      // MikroORM `@Property({ version: true })`.
      const version = call.name === 'Property' ? objectProperty(call.args[0], 'version') : undefined;
      return version?.kind === ts.SyntaxKind.TrueKeyword;
    }),
  );
}

// The entity class or one it extends (such as a shared base entity) declares a version column.
function classHasVersionColumn(type: TypeAdapter, checker: CheckerAdapter, depth = 0): boolean {
  if (depth > MAX_BASE_TYPE_DEPTH) return false;
  const declaration = type.getSymbol()?.declarations?.find(ts.isClassDeclaration);
  if (!declaration) return false;
  if (hasVersionMember(declaration)) return true;
  const base = declaration.heritageClauses?.find((clause) => clause.token === ts.SyntaxKind.ExtendsKeyword)?.types[0];
  return !!base && classHasVersionColumn(checker.getTypeAtLocation(base), checker, depth + 1);
}

// A MikroORM `@Version` entity rejects a stale flush.
function hasVersionColumn(record: Identifier, checker: CheckerAdapter): boolean {
  return classHasVersionColumn(checker.getNonNullableType(checker.getTypeAtLocation(record)), checker);
}

// `em`, `this.em` or `orm.em` as the variable or `this` it starts from and the property names after.
function managerPath(expression: Expression, checker: CheckerAdapter): unknown[] | undefined {
  const value = ts.skipOuterExpressions(expression);
  if (value.kind === ts.SyntaxKind.ThisKeyword) return ['this'];
  if (ts.isIdentifier(value)) {
    const symbol = checker.getSymbolAtLocation(value);
    return symbol && [symbol];
  }
  if (!ts.isPropertyAccessExpression(value)) return;
  const base = managerPath(value.expression, checker);
  return base && [...base, value.name.text];
}

// `em` and `em`, `this.em` and `this.em`, or `orm.em` and `orm.em`; anything else (`em.fork()`, two
// managers) is not proven to be the same unit of work.
function sameManager(left: Expression | undefined, right: Expression, checker: CheckerAdapter): boolean {
  const leftPath = left && managerPath(managerOf(left), checker);
  const rightPath = managerPath(right, checker);
  if (!leftPath || !rightPath || leftPath.length !== rightPath.length) return false;
  return leftPath.every((part, index) => part === rightPath[index]);
}

// `const next = wallet.balance - amount` later written as `balance: next` or `{ balance }`: the
// expression a `const` local holds, or the value itself.
function computedValue(expression: Expression, checker: CheckerAdapter): Expression {
  let value = ts.skipOuterExpressions(expression);
  if (!ts.isIdentifier(value)) return value;
  const visited = new Set<Node>();
  while (ts.isIdentifier(value) && !visited.has(value)) {
    const initializer = constInitializer(value, checker);
    if (!initializer) break;
    visited.add(value);
    value = initializer;
  }
  return value;
}

function writtenValue(property: WrittenProperty, checker: CheckerAdapter): Expression {
  return computedValue(ts.isShorthandPropertyAssignment(property) ? property.name : property.initializer, checker);
}

// An untyped value, such as a column of a plain Knex row.
function isAnyType(node: Node, checker: CheckerAdapter): boolean {
  return (checker.getTypeAtLocation(node).flags & ts.TypeFlags.Any) !== 0;
}

export {
  computedValue,
  flushedLibrary,
  hasTransactionOption,
  hasVersionColumn,
  isAnyType,
  isEntityWrite,
  declaredInMatchingPackage,
  propertyAccessCallee,
  writtenValueIndex,
  readLibrary,
  sameManager,
  savedEntityArguments,
  writesThroughTransaction,
  writtenProperties,
  writtenValue,
};
export type { ReadModifyWriteLibrary, WrittenProperty };
