// The MikroORM packages whose declarations count as MikroORM: the core, the SQL layer, the drivers
// and, from v7, the decorators.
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

export { MIKRO_ORM_PACKAGES };
