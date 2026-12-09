// guard-query-per-request queries for MikroORM, Knex, Kysely, Objection, mysql2 and the MongoDB
// driver, recognized by where the called method is declared.
import { ts } from '../engine/compiler.js';
import { isUnshadowedGlobal } from '../../shared/analysis/ast-semantics.js';
import { awaitedPromiseGroupInput, outerParentheses } from '../analysis/call-syntax.js';
import { declaredInPackage, propertyName } from '../schema/ts-helpers.js';
import { isMikroOrmQueryBuilderMethod, isMikroOrmQueryMethod } from '../orm/mikro-orm-packages.js';
import { bindingUses } from '../request/http-options-writes.js';
import { insideUnusedLocalFunction } from './guard-queries.js';
import type { CallExpression, Node, PropertyAccessExpression } from 'typescript';
import type { CheckerAdapter, PerformanceRuleContext } from '../../shared/types.js';

/** When a matched call actually reaches the database. */
type Execution = 'call' | 'awaited-chain' | 'read-cursor';

/** The methods of one library that run a query. */
interface LibraryQueries {
  packages: readonly string[];
  methods: ReadonlySet<string>;
  // 'call' runs on the call itself; builder chains run when awaited or returned; cursors run when read.
  execution: Execution;
  // A stricter ownership test than the package, when the package also declares in-memory methods.
  owns?: (access: PropertyAccessExpression, checker: CheckerAdapter) => boolean;
}

const KNEX = ['knex'];
const AWAITABLE_BUILDERS = [...KNEX, 'objection'];

// Cursor methods that fetch documents.
const CURSOR_READS = new Set(['toArray', 'next', 'tryNext', 'hasNext', 'forEach']);

const LIBRARIES: readonly LibraryQueries[] = [
  {
    packages: [],
    owns: (access, checker) =>
      isMikroOrmQueryMethod(access, checker) &&
      !(access.name.text === 'count' && isMikroOrmQueryBuilderMethod(access, checker)),
    methods: new Set([
      'find',
      'findOne',
      'findOneOrFail',
      'findAll',
      'findAndCount',
      'findByCursor',
      'count',
      'execute',
      'getResult',
      'getResultList',
      'getSingleResult',
      'getCount',
    ]),
    execution: 'call',
  },
  {
    packages: [],
    owns: isMikroOrmQueryBuilderMethod,
    methods: new Set(['count']),
    execution: 'awaited-chain',
  },
  {
    packages: ['mongodb'],
    methods: new Set(['findOne', 'countDocuments', 'estimatedDocumentCount', 'distinct']),
    execution: 'call',
  },
  { packages: ['mongodb'], methods: new Set(['find', 'aggregate']), execution: 'read-cursor' },
  { packages: ['mysql2'], methods: new Set(['query', 'execute']), execution: 'call' },
  {
    packages: ['kysely'],
    methods: new Set(['execute', 'executeTakeFirst', 'executeTakeFirstOrThrow']),
    execution: 'call',
  },
  {
    packages: AWAITABLE_BUILDERS,
    methods: new Set([
      'query',
      'table',
      'first',
      'select',
      'where',
      'andWhere',
      'whereIn',
      'whereRaw',
      'whereNull',
      'whereNotNull',
      'pluck',
      'count',
      'countDistinct',
      'page',
      'range',
      'limit',
      'offset',
      'orderBy',
      'findById',
      'findByIds',
      'findOne',
      'withGraphFetched',
      'withGraphJoined',
      'resultSize',
    ]),
    execution: 'awaited-chain',
  },
];

const LIBRARY_QUERY_NAMES: ReadonlySet<string> = new Set([
  'then',
  ...LIBRARIES.flatMap((library) => [...library.methods]),
]);

function invokesPromiseCallback(consumer: CallExpression, checker: CheckerAdapter): boolean {
  const then = ts.skipOuterExpressions(consumer.expression);
  if (!ts.isPropertyAccessExpression(then) || then.name.text !== 'then') return false;
  const receiver = ts.skipOuterExpressions(then.expression);
  if (!ts.isCallExpression(receiver) || receiver.arguments.length !== 0) return false;
  const resolve = ts.skipOuterExpressions(receiver.expression);
  return (
    ts.isPropertyAccessExpression(resolve) &&
    resolve.name.text === 'resolve' &&
    isUnshadowedGlobal(resolve.expression, 'Promise', checker)
  );
}

function localBuilderRuns(value: Node, checker: CheckerAdapter): boolean {
  const declaration = value.parent;
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    declaration.initializer !== value ||
    !ts.isIdentifier(declaration.name)
  ) {
    return false;
  }
  const enclosingMethod = ts.findAncestor(declaration, ts.isMethodDeclaration);
  return bindingUses(declaration, checker).some((reference) => {
    if (enclosingMethod && insideUnusedLocalFunction(reference, enclosingMethod, checker)) return false;
    const use = outerParentheses(reference);
    const parent = use.parent;
    if (ts.isAwaitExpression(parent) || ts.isReturnStatement(parent)) return true;
    if (ts.isExpression(use) && awaitedPromiseGroupInput(use, checker)) return true;
    if (!ts.isPropertyAccessExpression(parent) || parent.expression !== use || parent.name.text !== 'then')
      return false;
    const accessOuter = outerParentheses(parent);
    return ts.isCallExpression(accessOuter.parent) && accessOuter.parent.expression === accessOuter;
  });
}

function callbackUseConsumesResult(useExpr: Node, checker: CheckerAdapter, visited: Set<CallExpression>): boolean {
  const outer = outerParentheses(useExpr);
  const parent = outer.parent;
  if (!ts.isCallExpression(parent)) return false;
  if (parent.expression === outer) return runsChain(parent, checker, visited);
  return parent.arguments[0] === outer && invokesPromiseCallback(parent, checker);
}

function storedCallbackConsumesResult(
  consumer: Node,
  callback: Node,
  checker: CheckerAdapter,
  visited: Set<CallExpression>,
): boolean {
  if (ts.isVariableDeclaration(consumer) && consumer.initializer === callback && ts.isIdentifier(consumer.name)) {
    return bindingUses(consumer, checker).some((ref) => callbackUseConsumesResult(ref, checker, visited));
  }
  if (ts.isPropertyAssignment(consumer) && consumer.initializer === callback) {
    const key = propertyName(consumer);
    const obj = consumer.parent;
    const decl = key && ts.isObjectLiteralExpression(obj) ? outerParentheses(obj).parent : undefined;
    if (!decl || !ts.isVariableDeclaration(decl) || !ts.isIdentifier(decl.name)) return false;
    return bindingUses(decl, checker).some((ref) => {
      const parent = outerParentheses(ref).parent;
      return (
        ts.isPropertyAccessExpression(parent) &&
        parent.name.text === key &&
        callbackUseConsumesResult(parent, checker, visited)
      );
    });
  }
  if (ts.isArrayLiteralExpression(consumer) && ts.isExpression(callback)) {
    const index = consumer.elements.indexOf(callback);
    const decl = index >= 0 ? outerParentheses(consumer).parent : undefined;
    if (!decl || !ts.isVariableDeclaration(decl) || !ts.isIdentifier(decl.name)) return false;
    return bindingUses(decl, checker).some((ref) => {
      const parent = outerParentheses(ref).parent;
      return (
        ts.isElementAccessExpression(parent) &&
        ts.isNumericLiteral(parent.argumentExpression) &&
        Number(parent.argumentExpression.text) === index &&
        callbackUseConsumesResult(parent, checker, visited)
      );
    });
  }
  return false;
}

// A builder runs when the whole chain is awaited or returned, so `knex('users').where(...)` stays
// quiet when `.first()` follows or when the builder is only stored.
function runsChain(call: CallExpression, checker: CheckerAdapter, visited: Set<CallExpression> = new Set()): boolean {
  if (visited.has(call)) return false;
  visited.add(call);
  const value = outerParentheses(call);
  const user = value.parent;
  if (
    ts.isAwaitExpression(user) ||
    ts.isReturnStatement(user) ||
    awaitedPromiseGroupInput(call, checker) ||
    localBuilderRuns(value, checker)
  ) {
    return true;
  }
  if (!ts.isArrowFunction(user) || user.body !== value) return false;
  const callback = outerParentheses(user);
  const consumer = callback.parent;
  if (ts.isReturnStatement(consumer)) return false;
  if (!ts.isCallExpression(consumer)) return storedCallbackConsumesResult(consumer, callback, checker, visited);
  if (consumer.expression === callback) return runsChain(consumer, checker, visited);
  if (!consumer.arguments.some((argument) => argument === callback)) return true;
  return consumer.arguments[0] === callback && invokesPromiseCallback(consumer, checker);
}

// A MongoDB cursor runs its query only when read, as in `collection.find(filter).limit(1).toArray()`.
function readsCursor(access: PropertyAccessExpression, checker: CheckerAdapter): boolean {
  let tail: Node = access.parent;
  for (let call: Node = tail; ts.isPropertyAccessExpression(call.parent);) {
    const next = call.parent;
    if (!ts.isCallExpression(next.parent) || next.parent.expression !== next) return false;
    if (CURSOR_READS.has(next.name.text)) return true;
    tail = next.parent;
    call = next.parent;
  }
  const outer = outerParentheses(tail);
  const outerParent = outer.parent;
  if (ts.isForOfStatement(outerParent) && outerParent.awaitModifier !== undefined && outerParent.expression === outer) {
    return true;
  }
  const declaration = outerParent;
  if (
    !declaration ||
    !ts.isVariableDeclaration(declaration) ||
    declaration.initializer !== outer ||
    !ts.isIdentifier(declaration.name)
  ) {
    return false;
  }
  const enclosingMethod = ts.findAncestor(declaration, ts.isMethodDeclaration);
  return bindingUses(declaration, checker).some((reference) => {
    if (enclosingMethod && insideUnusedLocalFunction(reference, enclosingMethod, checker)) return false;
    const use = outerParentheses(reference);
    const parent = use.parent;
    if (ts.isForOfStatement(parent) && parent.awaitModifier !== undefined && parent.expression === use) return true;
    if (!ts.isPropertyAccessExpression(parent) || parent.expression !== use) return false;
    const accessOuter = outerParentheses(parent);
    if (!ts.isCallExpression(accessOuter.parent) || accessOuter.parent.expression !== accessOuter) return false;
    return CURSOR_READS.has(parent.name.text) || readsCursor(parent, checker);
  });
}

function executes(
  call: CallExpression,
  access: PropertyAccessExpression,
  execution: Execution,
  checker: CheckerAdapter,
): boolean {
  if (execution === 'awaited-chain') return runsChain(call, checker);
  return execution === 'read-cursor' ? readsCursor(access, checker) : true;
}

function isLibraryQuery(call: CallExpression, context: PerformanceRuleContext): boolean {
  const access = ts.skipOuterExpressions(call.expression);
  if (ts.isIdentifier(access)) return runsChain(call, context.checker) && context.isPackageType(access, KNEX, ['Knex']);
  if (!ts.isPropertyAccessExpression(access)) return false;
  const name = access.name.text;
  if (name === 'then') return context.isPackageType(access.expression, AWAITABLE_BUILDERS, ['QueryBuilder']);
  return LIBRARIES.some(
    (library) =>
      library.methods.has(name) &&
      executes(call, access, library.execution, context.checker) &&
      (library.owns
        ? library.owns(access, context.checker)
        : declaredInPackage(access, context.checker, library.packages)),
  );
}

export { LIBRARY_QUERY_NAMES, invokesPromiseCallback, isLibraryQuery };
