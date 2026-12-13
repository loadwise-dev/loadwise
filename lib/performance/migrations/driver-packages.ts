// Database driver packages by dialect, shared by migration discovery and the raw-SQL index checks so
// both read a project's dialect the same way.

// Medusa's framework package bundles MikroORM's PostgreSQL driver; Medusa supports no other
// database.
const POSTGRES_PACKAGES = [
  'pg',
  'postgres',
  'pg-promise',
  'pg-native',
  '@neondatabase/serverless',
  '@vercel/postgres',
  '@mikro-orm/postgresql',
  '@medusajs/framework',
];
const MYSQL_PACKAGES = [
  'mysql2',
  'mysql',
  'mariadb',
  '@planetscale/database',
  '@mikro-orm/mysql',
  '@mikro-orm/mariadb',
];
const SQLITE_PACKAGES = ['sqlite3', 'better-sqlite3', '@mikro-orm/sqlite', '@mikro-orm/better-sqlite'];
const SQL_SERVER_PACKAGES = ['tedious', 'mssql', '@mikro-orm/mssql'];

export { MYSQL_PACKAGES, POSTGRES_PACKAGES, SQLITE_PACKAGES, SQL_SERVER_PACKAGES };
