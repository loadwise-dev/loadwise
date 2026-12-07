// The libraries `check-then-update-race` recognizes: which calls read one row or document, which
// calls write values back, which chain methods lock or scope the read, and how a Redis GET then SET
// loses an increment. Each library is decided from the package that declares the called method.
import { ts } from '../engine/compiler.js';
import {
  declaredInPackage,
  decoratorCall,
  decoratorsOf,
  objectProperty,
  packageOf,
  symbolDeclarations,
} from '../schema/ts-helpers.js';
import { isTypeormPackage } from '../orm/orm-owners.js';
import type {
  CallExpression,
  ClassDeclaration,
  Expression,
  Identifier,
  Node,
  PropertyAccessExpression,
  PropertyAssignment,
} from 'typescript';
import type { CheckerAdapter, TypeAdapter } from '../../shared/types.js';

interface ReadModifyWriteLibrary {
  /** Whether the called method is declared by this library. */
  readonly declares: (callee: PropertyAccessExpression, checker: CheckerAdapter) => boolean;
  /** Calls that resolve to one row, document or entity. */
  readonly readMethods: ReadonlySet<string>;
  /** Calls whose object-literal arguments hold the values written. */
  readonly writeMethods: ReadonlySet<string>;
  /** Calls that write back the entities passed to them (`repository.save(entity)`). */
  readonly entityWriteMethods: ReadonlySet<string>;
  /** Calls that write back every entity the unit of work loaded (`em.flush()`). */
  readonly flushMethods: ReadonlySet<string>;
}

// Chain methods that lock the row read (`.forUpdate()`, Drizzle `.for('update')`, TypeORM
// `.setLock()`) or run it on a transaction (`.transacting(trx)`, Mongoose `.session(session)`).
const LOCKING_CHAIN_METHODS = new Set([
  'for',
  'forKeyShare',
  'forNoKeyUpdate',
  'forShare',
  'forUpdate',
  'session',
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

const REDIS_PACKAGES = ['ioredis', 'redis', '@redis/client'];
// Write command -> read command, with the number of leading key arguments both take.
const REDIS_WRITES = new Map([
  ['set', { read: 'get', keyCount: 1 }],
  ['hset', { read: 'hget', keyCount: 2 }],
]);
const NUMBER_PARSERS = new Set(['Number', 'parseInt', 'parseFloat']);
const STRING_CONVERTERS = new Set(['String']);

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
  writeMethods: new Set(['set']),
  entityWriteMethods: none,
  flushMethods: none,
};

const LIBRARIES: readonly ReadModifyWriteLibrary[] = [
  {
    // Kept on the original lookup, which also recognizes a project model when the types are missing.
    declares: (callee, checker) => declaredInPackage(callee, checker, ['mongoose', 'sequelize']),
    readMethods: new Set(['findById', 'findOne', 'findByPk']),
    writeMethods: new Set(['updateOne', 'update', 'findByIdAndUpdate', 'findOneAndUpdate']),
    entityWriteMethods: none,
    flushMethods: none,
  },
  {
    declares: (callee, checker) => declaredInMatchingPackage(callee, checker, isTypeormPackage),
    readMethods: new Set(['findOne', 'findOneBy', 'findOneOrFail', 'findOneByOrFail', 'getOne', 'getOneOrFail']),
    writeMethods: new Set(['update', 'save', 'set']),
    entityWriteMethods: new Set(['save']),
    flushMethods: none,
  },
  {
    declares: (callee, checker) => declaredInMatchingPackage(callee, checker, (name) => name.startsWith('@mikro-orm/')),
    readMethods: new Set(['findOne', 'findOneOrFail']),
    writeMethods: new Set(['nativeUpdate']),
    entityWriteMethods: new Set(['persistAndFlush']),
    flushMethods: new Set(['flush']),
  },
  DRIZZLE,
  {
    declares: inPackages('knex'),
    readMethods: new Set(['first']),
    writeMethods: new Set(['update']),
    entityWriteMethods: none,
    flushMethods: none,
  },
  {
    declares: inPackages('objection'),
    readMethods: new Set(['findById', 'findOne', 'first']),
    writeMethods: new Set([
      'patch',
      'update',
      'patchAndFetch',
      'patchAndFetchById',
      'updateAndFetch',
      'updateAndFetchById',
    ]),
    entityWriteMethods: none,
    flushMethods: none,
  },
  {
    declares: inPackages('kysely'),
    readMethods: new Set(['executeTakeFirst', 'executeTakeFirstOrThrow']),
    writeMethods: new Set(['set']),
    entityWriteMethods: none,
    flushMethods: none,
  },
  {
    declares: inPackages('mongodb'),
    readMethods: new Set(['findOne']),
    writeMethods: new Set(['updateOne', 'findOneAndUpdate']),
    entityWriteMethods: none,
    flushMethods: none,
  },
];

function libraryFor(
  callee: PropertyAccessExpression,
  checker: CheckerAdapter,
  methods: (library: ReadModifyWriteLibrary) => ReadonlySet<string>,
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

function chainLocksOrScopes(calls: readonly CallExpression[]): boolean {
  return calls.some((call) => {
    const callee = propertyAccessCallee(call);
    return !!callee && LOCKING_CHAIN_METHODS.has(callee.name.text);
  });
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
  if (chainLocksOrScopes(calls)) return;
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

function writesThroughTransaction(call: CallExpression): boolean {
  return chainLocksOrScopes(chainCalls(outermostChainCall(call)));
}

function isValueWrite(callee: PropertyAccessExpression, checker: CheckerAdapter): boolean {
  return !!libraryFor(callee, checker, (library) => library.writeMethods);
}

function isEntityWrite(callee: PropertyAccessExpression, checker: CheckerAdapter): boolean {
  return !!libraryFor(callee, checker, (library) => library.entityWriteMethods);
}

// The library whose unit of work `callee` flushes, writing back every record it loaded.
function flushedLibrary(callee: PropertyAccessExpression, checker: CheckerAdapter): ReadModifyWriteLibrary | undefined {
  return libraryFor(callee, checker, (library) => library.flushMethods);
}

// `{ balance: x }` and MongoDB's `{ $set: { balance: x } }` both write `balance`.
function writtenProperties(argument: Expression): readonly PropertyAssignment[] {
  const literal = ts.skipOuterExpressions(argument);
  if (!ts.isObjectLiteralExpression(literal)) return [];
  return literal.properties.flatMap((property) => {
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

// ---- Redis GET then SET ----

function calledName(call: CallExpression): string | undefined {
  const callee = ts.skipOuterExpressions(call.expression);
  if (ts.isIdentifier(callee)) return callee.text;
}

// `Number(v)`, `parseInt(v ?? '0', 10)` or `+v`: the variable a numeric conversion parses.
function parsedVariable(expression: Expression): Identifier | undefined {
  const value = ts.skipOuterExpressions(expression);
  let parsed: Expression | undefined;
  if (ts.isPrefixUnaryExpression(value) && value.operator === ts.SyntaxKind.PlusToken) parsed = value.operand;
  else if (ts.isCallExpression(value) && NUMBER_PARSERS.has(calledName(value) ?? '')) parsed = value.arguments[0];
  if (!parsed) return;
  parsed = ts.skipOuterExpressions(parsed);
  if (
    ts.isBinaryExpression(parsed) &&
    (parsed.operatorToken.kind === ts.SyntaxKind.QuestionQuestionToken ||
      parsed.operatorToken.kind === ts.SyntaxKind.BarBarToken)
  )
    parsed = ts.skipOuterExpressions(parsed.left);
  return ts.isIdentifier(parsed) ? parsed : undefined;
}

// `String(n)` and `n.toString()` only format the number written.
function unwrapStringConversion(expression: Expression): Expression {
  const value = ts.skipOuterExpressions(expression);
  if (!ts.isCallExpression(value)) return value;
  if (STRING_CONVERTERS.has(calledName(value) ?? '') && value.arguments[0])
    return ts.skipOuterExpressions(value.arguments[0]);
  const callee = propertyAccessCallee(value);
  if (callee?.name.text === 'toString' && value.arguments.length === 0)
    return ts.skipOuterExpressions(callee.expression);
  return value;
}

// A key with a call in it (`nextKey()`) may differ between the read and the write.
function containsCall(node: Node): boolean {
  return ts.isCallExpression(node) || !!ts.forEachChild(node, (child) => containsCall(child) || undefined);
}

function sameKeys(left: readonly Expression[], right: readonly Expression[], count: number): boolean {
  if (left.length < count || right.length < count) return false;
  for (let index = 0; index < count; index++) {
    const leftKey = ts.skipOuterExpressions(left[index]);
    const rightKey = ts.skipOuterExpressions(right[index]);
    if (containsCall(leftKey) || leftKey.getText() !== rightKey.getText()) return false;
  }
  return true;
}

function isRedisCommand(callee: PropertyAccessExpression, checker: CheckerAdapter): boolean {
  return declaredInMatchingPackage(callee, checker, (name) => REDIS_PACKAGES.includes(name));
}

// `const value = await redis.get(key)`, the read the write parsed.
function redisReadOf(variable: Identifier, checker: CheckerAdapter): CallExpression | undefined {
  const declaration = checker.getSymbolAtLocation(variable)?.valueDeclaration;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return;
  const initializer = ts.skipOuterExpressions(declaration.initializer);
  if (!ts.isAwaitExpression(initializer)) return;
  const read = ts.skipOuterExpressions(initializer.expression);
  return ts.isCallExpression(read) ? read : undefined;
}

// WATCH makes the later EXEC fail when the key changed after the read.
function watchesKeys(write: CallExpression, checker: CheckerAdapter): boolean {
  const scope = ts.findAncestor(write, ts.isFunctionLike);
  return (
    !!scope &&
    !!(function visit(node: Node): boolean | undefined {
      if (ts.isCallExpression(node)) {
        const callee = propertyAccessCallee(node);
        if (callee && callee.name.text.toLowerCase() === 'watch' && isRedisCommand(callee, checker)) return true;
      }
      return ts.forEachChild(node, visit);
    })(scope)
  );
}

/** `redis.set(key, Number(await redis.get(key)) + amount)`: the new value is computed from the read. */
function isRedisReadModifyWrite(call: CallExpression, checker: CheckerAdapter): boolean {
  const callee = propertyAccessCallee(call);
  const command = callee && REDIS_WRITES.get(callee.name.text.toLowerCase());
  if (!callee || !command || !isRedisCommand(callee, checker)) return false;
  const written = call.arguments[command.keyCount];
  const value = written && unwrapStringConversion(written);
  if (!value || !ts.isBinaryExpression(value)) return false;
  const operator = value.operatorToken.kind;
  if (operator !== ts.SyntaxKind.PlusToken && operator !== ts.SyntaxKind.MinusToken) return false;
  const matched = [value.left, value.right].some((operand) => {
    const variable = parsedVariable(operand);
    const read = variable && redisReadOf(variable, checker);
    const readCallee = read && propertyAccessCallee(read);
    return (
      !!readCallee &&
      readCallee.name.text.toLowerCase() === command.read &&
      isRedisCommand(readCallee, checker) &&
      sameKeys(read.arguments, call.arguments, command.keyCount)
    );
  });
  return matched && !watchesKeys(call, checker);
}

export {
  flushedLibrary,
  hasVersionColumn,
  isEntityWrite,
  isRedisReadModifyWrite,
  isValueWrite,
  readLibrary,
  writesThroughTransaction,
  writtenProperties,
};
export type { ReadModifyWriteLibrary };
