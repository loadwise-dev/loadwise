// The MikroORM packages whose declarations count as MikroORM: the core, the SQL layer, the drivers
// and, from v7, the decorators.
import { ts } from '../../shared/analysis/compiler.js';
import { declaredInPackage, resolvedSymbol } from '../schema/ts-helpers.js';
import type { Node } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

const MIKRO_ORM_PACKAGES: readonly string[] = [
  '@mikro-orm/core',
  '@mikro-orm/knex',
  '@mikro-orm/sql',
  '@mikro-orm/postgresql',
  '@mikro-orm/mysql',
  '@mikro-orm/mariadb',
  '@mikro-orm/sqlite',
  '@mikro-orm/better-sqlite',
  '@mikro-orm/libsql',
  '@mikro-orm/mssql',
  '@mikro-orm/mongodb',
  '@mikro-orm/decorators',
];
const QUERY_BUILDER_OWNERS = new Set(['QueryBuilder']);

// The classes whose methods talk to the database. `Collection.count()` and friends read the loaded
// items in memory, so they are not queries.
const QUERY_OWNERS = new Set([
  'EntityManager',
  'SqlEntityManager',
  'MongoEntityManager',
  'EntityRepository',
  'SqlEntityRepository',
  'MongoEntityRepository',
  ...QUERY_BUILDER_OWNERS,
]);

function isOwnedByMikroOrm(callee: Node, checker: CheckerAdapter, owners: ReadonlySet<string>): boolean {
  if (!declaredInPackage(callee, checker, MIKRO_ORM_PACKAGES)) return false;
  const declarations = resolvedSymbol(callee, checker)?.declarations ?? [];
  return (
    declarations.length > 0 &&
    declarations.every((declaration: Node) => {
      const owner = declaration.parent;
      const isOwner = owner && (ts.isClassDeclaration(owner) || ts.isInterfaceDeclaration(owner));
      return Boolean(isOwner && owner.name && owners.has(owner.name.text));
    })
  );
}

// True when the called method is declared by a MikroORM entity manager, repository or query builder.
function isMikroOrmQueryMethod(callee: Node, checker: CheckerAdapter): boolean {
  return isOwnedByMikroOrm(callee, checker, QUERY_OWNERS);
}

// True when the called method is declared on a MikroORM QueryBuilder.
function isMikroOrmQueryBuilderMethod(callee: Node, checker: CheckerAdapter): boolean {
  return isOwnedByMikroOrm(callee, checker, QUERY_BUILDER_OWNERS);
}

export { MIKRO_ORM_PACKAGES, isMikroOrmQueryBuilderMethod, isMikroOrmQueryMethod };
