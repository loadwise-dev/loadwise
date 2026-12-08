// guard-query-per-request queries for MikroORM, Knex, Kysely, Objection, mysql2 and the MongoDB
// driver, recognized by where the called method is declared.
import { ts } from '../engine/compiler.js';
import { declaredInPackage } from '../schema/ts-helpers.js';
import { MIKRO_ORM_PACKAGES } from '../orm/mikro-orm-packages.js';
import type { Node, PropertyAccessExpression } from 'typescript';
import type { PerformanceRuleContext } from '../../shared/types.js';

/** The methods of one library that run a query. */
interface LibraryQueries {
  packages: readonly string[];
  methods: ReadonlySet<string>;
  // Builder methods run only when the whole chain is awaited or returned.
  chainEndOnly: boolean;
}

const LIBRARIES: readonly LibraryQueries[] = [
  {
    packages: MIKRO_ORM_PACKAGES,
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
    chainEndOnly: false,
  },
  {
    packages: ['mongodb'],
    methods: new Set(['find', 'findOne', 'aggregate', 'countDocuments', 'estimatedDocumentCount', 'distinct']),
    chainEndOnly: false,
  },
  { packages: ['mysql2'], methods: new Set(['query', 'execute']), chainEndOnly: false },
  {
    packages: ['kysely'],
    methods: new Set(['execute', 'executeTakeFirst', 'executeTakeFirstOrThrow']),
    chainEndOnly: false,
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
    chainEndOnly: true,
  },
];

const LIBRARY_QUERY_NAMES: ReadonlySet<string> = new Set(LIBRARIES.flatMap((library) => [...library.methods]));

// A builder runs when the whole chain is awaited or returned, so `knex('users').where(...)` stays
// quiet when `.first()` follows or when the builder is only stored.
function runsChain(access: PropertyAccessExpression): boolean {
  let value: Node = access.parent;
  while (ts.isParenthesizedExpression(value.parent)) value = value.parent;
  const user = value.parent;
  return ts.isAwaitExpression(user) || ts.isReturnStatement(user) || (ts.isArrowFunction(user) && user.body === value);
}

function isLibraryQuery(access: PropertyAccessExpression, context: PerformanceRuleContext): boolean {
  const name = access.name.text;
  return LIBRARIES.some(
    (library) =>
      library.methods.has(name) &&
      (!library.chainEndOnly || runsChain(access)) &&
      declaredInPackage(access, context.checker, library.packages),
  );
}

export { LIBRARY_QUERY_NAMES, isLibraryQuery };
