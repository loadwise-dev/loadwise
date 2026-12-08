// The libraries `check-then-update-race` recognizes: which calls read one row or document, which
// calls write values back, which chain methods lock or scope the read, and how a Redis GET then SET
// loses an increment. Each library is decided from the package that declares the called method.
import { ts } from '../engine/compiler.js';
import {
  declaredInPackage,
  decoratorCall,
  decoratorsOf,
  initializerOf,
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
import type { CheckerAdapter, SymbolAdapter, TypeAdapter } from '../../shared/types.js';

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
// Mongoose `document.updateOne(update)` takes the update first, unlike `Model.updateOne(filter,
// update)`; a MikroORM repository's `nativeUpdate(where, data)` has no entity argument first.
const OWNER_VALUE_INDEXES = [
  { method: 'updateOne', owner: (name: string) => name === 'Document', index: 0 },
  { method: 'nativeUpdate', owner: (name: string) => name.includes('Repository'), index: 1 },
];

const REDIS_PACKAGES = ['ioredis', 'redis', '@redis/client'];
// Write command -> read command, with the number of leading key arguments both take.
const REDIS_WRITES = new Map([
  ['set', { read: 'get', keyCount: 1 }],
  ['hset', { read: 'hget', keyCount: 2 }],
]);
// Commands that queue the writes after them; without WATCH the queued write still uses the stale read.
const REDIS_QUEUES = new Set(['multi', 'pipeline']);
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
  const value = ts.skipOuterExpressions(expression);
  const symbol =
    ts.isShorthandPropertyAssignment(value.parent) && value.parent.name === value
      ? checker.getShorthandAssignmentValueSymbol(value.parent)
      : ts.isIdentifier(value) && checker.getSymbolAtLocation(value);
  const declaration = symbol ? symbol.valueDeclaration : undefined;
  if (!declaration || !ts.isVariableDeclaration(declaration) || !declaration.initializer) return value;
  const isConst =
    ts.isVariableDeclarationList(declaration.parent) && (declaration.parent.flags & ts.NodeFlags.Const) !== 0;
  return isConst ? ts.skipOuterExpressions(declaration.initializer) : value;
}

function writtenValue(property: WrittenProperty, checker: CheckerAdapter): Expression {
  return computedValue(ts.isShorthandPropertyAssignment(property) ? property.name : property.initializer, checker);
}

// An untyped value, such as a column of a plain Knex row.
function isAnyType(node: Node, checker: CheckerAdapter): boolean {
  return (checker.getTypeAtLocation(node).flags & ts.TypeFlags.Any) !== 0;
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

function isAssignmentTo(node: Node, symbol: SymbolAdapter, checker: CheckerAdapter): boolean {
  let target: Node | undefined;
  if (
    ts.isBinaryExpression(node) &&
    node.operatorToken.kind >= ts.SyntaxKind.FirstAssignment &&
    node.operatorToken.kind <= ts.SyntaxKind.LastAssignment
  )
    target = node.left;
  else if (
    (ts.isPrefixUnaryExpression(node) || ts.isPostfixUnaryExpression(node)) &&
    (node.operator === ts.SyntaxKind.PlusPlusToken || node.operator === ts.SyntaxKind.MinusMinusToken)
  )
    target = node.operand;
  return !!target && ts.isIdentifier(target) && checker.getSymbolAtLocation(target) === symbol;
}

// A `const` or a parameter the function never reassigns names the same value at the read and the
// write; a `let` such as `key = 'snapshot'` in between may not.
function isStableBinding(identifier: Identifier, checker: CheckerAdapter): boolean {
  const symbol = checker.getSymbolAtLocation(identifier);
  const declaration = symbol?.valueDeclaration;
  if (!symbol || !declaration) return false;
  if (ts.isVariableDeclaration(declaration))
    return ts.isVariableDeclarationList(declaration.parent) && (declaration.parent.flags & ts.NodeFlags.Const) !== 0;
  if (!ts.isParameter(declaration)) return false;
  return !(function reassigned(node: Node): boolean {
    return isAssignmentTo(node, symbol, checker) || !!ts.forEachChild(node, (child) => reassigned(child) || undefined);
  })(declaration.parent);
}

// Every variable in the key (`points:${userId}`) is stable; property names (`config.prefix`) are not
// variables.
function hasStableBindings(key: Node, checker: CheckerAdapter): boolean {
  if (ts.isIdentifier(key)) return isStableBinding(key, checker);
  if (ts.isPropertyAccessExpression(key)) return hasStableBindings(key.expression, checker);
  return !ts.forEachChild(key, (child) => !hasStableBindings(child, checker) || undefined);
}

// The variables an expression reads, in order; property names (`config.prefix`) are not variables.
function referencedVariables(node: Node, found: Identifier[] = []): Identifier[] {
  if (ts.isIdentifier(node)) found.push(node);
  else if (ts.isPropertyAccessExpression(node)) referencedVariables(node.expression, found);
  else ts.forEachChild(node, (child) => void referencedVariables(child, found));
  return found;
}

// Same text and every variable resolving to the same declaration, so a shadowing `key` in an inner
// block or a second client named alike does not match.
function sameExpression(left: Expression, right: Expression, checker: CheckerAdapter): boolean {
  const leftValue = ts.skipOuterExpressions(left);
  const rightValue = ts.skipOuterExpressions(right);
  if (leftValue.getText() !== rightValue.getText()) return false;
  const leftVariables = referencedVariables(leftValue);
  const rightVariables = referencedVariables(rightValue);
  return leftVariables.every(
    (variable, index) => checker.getSymbolAtLocation(variable) === checker.getSymbolAtLocation(rightVariables[index]),
  );
}

function sameKeys(
  left: readonly Expression[],
  right: readonly Expression[],
  count: number,
  checker: CheckerAdapter,
): boolean {
  if (left.length < count || right.length < count) return false;
  for (let index = 0; index < count; index++) {
    const leftKey = ts.skipOuterExpressions(left[index]);
    if (containsCall(leftKey) || !sameExpression(leftKey, right[index], checker)) return false;
    if (!hasStableBindings(leftKey, checker)) return false;
  }
  return true;
}

function isRedisCommand(callee: PropertyAccessExpression, checker: CheckerAdapter): boolean {
  return declaredInMatchingPackage(callee, checker, (name) => REDIS_PACKAGES.includes(name));
}

function localClosureName(node: Node): Identifier | undefined {
  if (ts.isFunctionDeclaration(node)) return node.name;
  if (!ts.isArrowFunction(node) && !ts.isFunctionExpression(node)) return;
  const declaration = node.parent;
  if (ts.isVariableDeclaration(declaration) && ts.isIdentifier(declaration.name)) return declaration.name;
}

function closureCanRun(closure: Node, block: Node, before: number, checker: CheckerAdapter): boolean {
  const name = localClosureName(closure);
  const symbol = name && checker.getSymbolAtLocation(name);
  if (!symbol) return true;
  const referenced = (node: Node): boolean => {
    if (node === closure || node === name || node.pos >= before) return false;
    return (
      (ts.isIdentifier(node) && checker.getSymbolAtLocation(node) === symbol) ||
      !!ts.forEachChild(node, (child) => referenced(child) || undefined)
    );
  };
  return referenced(block);
}

// `const value = await redis.get(key)`, the read the write parsed.
function redisReadOf(variable: Identifier, checker: CheckerAdapter): CallExpression | undefined {
  // A `let` reassigned after the GET may no longer hold what was read.
  const symbol = checker.getSymbolAtLocation(variable);
  const declaration = symbol?.valueDeclaration;
  if (!symbol || !declaration || !ts.isVariableDeclaration(declaration)) return;
  if (!isStableBinding(variable, checker)) {
    const block = ts.findAncestor(declaration, ts.isBlock);
    if (!block || declaration.end >= variable.pos || variable.end > block.end) return;
    const reassigned = (node: Node): boolean => {
      if (node.end <= declaration.end || node.pos >= variable.pos) return false;
      if (ts.isFunctionLike(node) && !closureCanRun(node, block, variable.pos, checker)) return false;
      return (
        isAssignmentTo(node, symbol, checker) || !!ts.forEachChild(node, (child) => reassigned(child) || undefined)
      );
    };
    if (reassigned(block)) return;
  }
  if (!declaration.initializer) return;
  const initializer = ts.skipOuterExpressions(declaration.initializer);
  if (!ts.isAwaitExpression(initializer)) return;
  const read = ts.skipOuterExpressions(initializer.expression);
  return ts.isCallExpression(read) ? read : undefined;
}

// Find the Redis client and whether the write is queued by MULTI or a non-transactional pipeline.
function redisQueue(receiver: Expression, checker: CheckerAdapter): PropertyAccessExpression | undefined {
  const value = ts.skipOuterExpressions(receiver);
  let current: Node | undefined = ts.isIdentifier(value) ? initializerOf(value, checker) : value;
  if (!current) return;
  while (ts.isCallExpression(current)) {
    const callee = propertyAccessCallee(current);
    if (!callee) return;
    if (REDIS_QUEUES.has(callee.name.text.toLowerCase()) && isRedisCommand(callee, checker)) return callee;
    current = ts.skipOuterExpressions(callee.expression);
  }
}

function executesQueuedWrite(write: CallExpression, checker: CheckerAdapter): boolean {
  let current = write;
  while (ts.isPropertyAccessExpression(current.parent)) {
    const callee = current.parent;
    const next = callee.parent;
    if (
      callee.expression !== current ||
      !ts.isCallExpression(next) ||
      next.expression !== callee ||
      callee.questionDotToken
    )
      break;
    if (callee.name.text.toLowerCase() === 'exec' && isRedisCommand(callee, checker)) return true;
    current = next;
  }
  return false;
}

function executesStoredQueue(write: CallExpression, receiver: Expression, checker: CheckerAdapter): boolean {
  const writeStatement = ts.findAncestor(write, ts.isStatement);
  if (!writeStatement || !ts.isBlock(writeStatement.parent)) return false;
  for (const statement of writeStatement.parent.statements) {
    if (statement.pos < writeStatement.end || !ts.isExpressionStatement(statement)) continue;
    let expression = ts.skipOuterExpressions(statement.expression);
    if (ts.isAwaitExpression(expression)) expression = ts.skipOuterExpressions(expression.expression);
    const callee = ts.isCallExpression(expression) && propertyAccessCallee(expression);
    if (
      callee &&
      callee.name.text.toLowerCase() === 'exec' &&
      isRedisCommand(callee, checker) &&
      sameExpression(callee.expression, receiver, checker)
    )
      return true;
  }
  return false;
}

function clearsClientWatch(callee: PropertyAccessExpression, client: Expression, checker: CheckerAdapter): boolean {
  const name = callee.name.text.toLowerCase();
  if (name !== 'unwatch' && name !== 'discard' && name !== 'exec') return false;
  const queue = redisQueue(callee.expression, checker);
  if (queue?.name.text.toLowerCase() === 'pipeline') return false;
  const receiver = queue?.expression ?? callee.expression;
  return sameExpression(receiver, client, checker);
}

function clearsWatch(node: Node, client: Expression, checker: CheckerAdapter): boolean {
  if (ts.isFunctionLike(node)) return false;
  if (ts.isCallExpression(node)) {
    const callee = propertyAccessCallee(node);
    if (callee && isRedisCommand(callee, checker) && clearsClientWatch(callee, client, checker)) return true;
  }
  return !!ts.forEachChild(node, (child) => clearsWatch(child, client, checker) || undefined);
}

// A directly awaited WATCH has to cover the read on the same client before MULTI/EXEC.
function watchesKeys(
  read: CallExpression,
  write: CallExpression,
  client: Expression,
  checker: CheckerAdapter,
): boolean {
  const readStatement = ts.findAncestor(read, ts.isStatement);
  const writeStatement = ts.findAncestor(write, ts.isStatement);
  const block = readStatement?.parent;
  if (!readStatement || !writeStatement || !block || !ts.isBlock(block) || block !== writeStatement.parent)
    return false;
  let protectedRead = false;
  for (const statement of block.statements) {
    if (statement === writeStatement) return protectedRead;
    if (clearsWatch(statement, client, checker)) protectedRead = false;
    if (statement.pos >= readStatement.pos || !ts.isExpressionStatement(statement)) continue;
    const awaited = ts.skipOuterExpressions(statement.expression);
    if (!ts.isAwaitExpression(awaited)) continue;
    const command = ts.skipOuterExpressions(awaited.expression);
    const callee = ts.isCallExpression(command) && propertyAccessCallee(command);
    if (
      callee &&
      ts.isCallExpression(command) &&
      callee.name.text.toLowerCase() === 'watch' &&
      isRedisCommand(callee, checker) &&
      sameExpression(callee.expression, client, checker) &&
      command.arguments.some((key) => sameKeys([key], read.arguments, 1, checker))
    ) {
      protectedRead = true;
    }
  }
  return false;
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
  const queue = redisQueue(callee.expression, checker);
  const receiver = ts.skipOuterExpressions(callee.expression);
  const client = queue?.expression ?? receiver;
  const stored = queue && ts.isIdentifier(receiver);
  const executes = !!stored && executesStoredQueue(call, receiver, checker);
  if (stored && !executes) return false;
  const transactionRuns =
    queue?.name.text.toLowerCase() === 'multi' && (executes || executesQueuedWrite(call, checker));
  return [value.left, value.right].some((operand) => {
    const variable = parsedVariable(operand);
    const read = variable && redisReadOf(variable, checker);
    const readCallee = read && propertyAccessCallee(read);
    return (
      !!read &&
      !!readCallee &&
      readCallee.name.text.toLowerCase() === command.read &&
      isRedisCommand(readCallee, checker) &&
      sameExpression(readCallee.expression, client, checker) &&
      sameKeys(read.arguments, call.arguments, command.keyCount, checker) &&
      !(transactionRuns && watchesKeys(read, call, client, checker))
    );
  });
}

export {
  computedValue,
  flushedLibrary,
  hasTransactionOption,
  hasVersionColumn,
  isAnyType,
  isEntityWrite,
  isRedisReadModifyWrite,
  writtenValueIndex,
  readLibrary,
  sameManager,
  savedEntityArguments,
  writesThroughTransaction,
  writtenProperties,
  writtenValue,
};
export type { ReadModifyWriteLibrary, WrittenProperty };
