// guard-query-per-request queries for MikroORM, Knex, Kysely, Objection, mysql2 and the MongoDB
// driver, recognized by where the called method is declared.
import { ts } from '../engine/compiler.js';
import { declaredInPackage } from '../schema/ts-helpers.js';
import { isMikroOrmQueryMethod } from '../orm/mikro-orm-packages.js';
import type { Node, PropertyAccessExpression } from 'typescript';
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

// Cursor methods that fetch documents.
const CURSOR_READS = new Set(['toArray', 'next', 'tryNext', 'hasNext', 'forEach']);

const LIBRARIES: readonly LibraryQueries[] = [
  {
    packages: [],
    owns: isMikroOrmQueryMethod,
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
    packages: ['knex', 'objection'],
    methods: new Set([
      'first',
      'select',
      'where',
      'andWhere',
      'whereIn',
      'pluck',
      'count',
      'limit',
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

const LIBRARY_QUERY_NAMES: ReadonlySet<string> = new Set(LIBRARIES.flatMap((library) => [...library.methods]));

// A builder runs when the whole chain is awaited or returned, so `knex('users').where(...)` stays
// quiet when `.first()` follows or when the builder is only stored.
function runsChain(access: PropertyAccessExpression): boolean {
  let value: Node = access.parent;
  while (ts.isParenthesizedExpression(value.parent)) value = value.parent;
  const user = value.parent;
  if (ts.isAwaitExpression(user) || ts.isReturnStatement(user)) return true;
  if (!ts.isArrowFunction(user) || user.body !== value) return false;
  let callback: Node = user;
  while (ts.isParenthesizedExpression(callback.parent)) callback = callback.parent;
  const consumer = callback.parent;
  // A helper may keep the callback for later rather than consume the returned builder here.
  return !ts.isCallExpression(consumer) || !consumer.arguments.some((argument) => argument === callback);
}

// A MongoDB cursor runs its query only when read, as in `collection.find(filter).limit(1).toArray()`.
function readsCursor(access: PropertyAccessExpression): boolean {
  for (let call: Node = access.parent; ts.isPropertyAccessExpression(call.parent);) {
    const next = call.parent;
    if (!ts.isCallExpression(next.parent) || next.parent.expression !== next) return false;
    if (CURSOR_READS.has(next.name.text)) return true;
    call = next.parent;
  }
  return false;
}

function executes(access: PropertyAccessExpression, execution: Execution): boolean {
  if (execution === 'awaited-chain') return runsChain(access);
  return execution === 'read-cursor' ? readsCursor(access) : true;
}

function isLibraryQuery(access: PropertyAccessExpression, context: PerformanceRuleContext): boolean {
  const name = access.name.text;
  return LIBRARIES.some(
    (library) =>
      library.methods.has(name) &&
      executes(access, library.execution) &&
      (library.owns
        ? library.owns(access, context.checker)
        : declaredInPackage(access, context.checker, library.packages)),
  );
}

export { LIBRARY_QUERY_NAMES, isLibraryQuery };
