// The clients and pools `pool-created-per-request-or-item` looks for: the module that exports each, how it is created
// and the packages whose typings must declare it, so a local class or function with the same name is not reported.
import { ts } from '../engine/compiler.js';
import { importedMember, unwrapExpression } from '../../shared/analysis/ast-semantics.js';
import type { CallExpression, Expression, NewExpression } from 'typescript';
import type { CheckerAdapter } from '../../shared/types.js';

interface DriverSpec {
  // The classes or factories that create a client or pool.
  members: readonly string[];
  declarations: readonly string[];
  // True when the package also exports the creator as its default (`import OpenAI from 'openai'`).
  defaultExport?: boolean;
  // Created by calling the member (`createPool()`) rather than with `new`.
  factory?: boolean;
  // Created through a static method of the member (`MikroORM.init()`).
  staticMethod?: string;
  // False when this call wraps a client the caller already owns instead of opening a connection.
  opensConnection?: (creation: CallExpression | NewExpression, checker: CheckerAdapter) => boolean;
}

interface DriverCreation {
  module: string;
  name: string;
  driver: DriverSpec;
  // The expression whose type must be declared by one of the driver's packages.
  creator: Expression;
}

const pgDeclarations = ['pg', '@types/pg', 'pg-pool', '@types/pg-pool'];
const pgDriver: DriverSpec = { members: ['Pool'], declarations: pgDeclarations };
const redisClient: DriverSpec = { members: ['createClient'], declarations: ['redis', '@redis/client'], factory: true };
const mysqlDriver: DriverSpec = {
  members: ['createPool', 'createConnection', 'createPoolCluster'],
  declarations: ['mysql2'],
  factory: true,
};
const sequelizeDriver: DriverSpec = {
  members: ['Sequelize'],
  declarations: ['sequelize', '@sequelize/core', 'sequelize-typescript'],
};
const mikroOrmPackages = [
  '@mikro-orm/core',
  '@mikro-orm/postgresql',
  '@mikro-orm/mysql',
  '@mikro-orm/mariadb',
  '@mikro-orm/sqlite',
  '@mikro-orm/better-sqlite',
  '@mikro-orm/libsql',
  '@mikro-orm/mssql',
  '@mikro-orm/mongodb',
];
const mikroOrmDriver: DriverSpec = {
  members: ['MikroORM'],
  declarations: mikroOrmPackages,
  factory: true,
  staticMethod: 'init',
};

// drizzle() opens a pool of its own only when given a connection string or `connection` options; given an existing
// client (`drizzle(pool)`, `drizzle({ client })`) it only wraps that client.
function drizzleOpensConnection(creation: CallExpression | NewExpression, checker: CheckerAdapter): boolean {
  const [config] = creation.arguments ?? [];
  if (!config) return false;
  const value = unwrapExpression(config);
  if (ts.isObjectLiteralExpression(value))
    return value.properties.some(
      (property) =>
        (ts.isPropertyAssignment(property) || ts.isShorthandPropertyAssignment(property)) &&
        ts.isIdentifier(property.name) &&
        property.name.text === 'connection',
    );
  return Boolean(checker.getTypeAtLocation(value).flags & ts.TypeFlags.StringLike);
}

const drizzleDriver: DriverSpec = {
  members: ['drizzle'],
  declarations: ['drizzle-orm'],
  factory: true,
  opensConnection: drizzleOpensConnection,
};

const drivers = new Map<string, DriverSpec>([
  ['pg', pgDriver],
  ['mongodb', { members: ['MongoClient'], declarations: ['mongodb'] }],
  ['@prisma/client', { members: ['PrismaClient'], declarations: ['@prisma/client', '.prisma/client'] }],
  ['redis', redisClient],
  ['@redis/client', { ...redisClient, declarations: ['@redis/client'] }],
  ['@aws-sdk/client-s3', { members: ['S3Client'], declarations: ['@aws-sdk/client-s3'] }],
  ['openai', { members: ['OpenAI'], declarations: ['openai'], defaultExport: true }],
  ['@anthropic-ai/sdk', { members: ['Anthropic'], declarations: ['@anthropic-ai/sdk'], defaultExport: true }],
  ['stripe', { members: ['Stripe'], declarations: ['stripe'], defaultExport: true }],
  ['ioredis', { members: ['Redis', 'Cluster'], declarations: ['ioredis'], defaultExport: true }],
  ['mysql2', mysqlDriver],
  ['mysql2/promise', mysqlDriver],
  ['postgres', { members: ['postgres'], declarations: ['postgres'], defaultExport: true, factory: true }],
  ['knex', { members: ['knex'], declarations: ['knex'], defaultExport: true, factory: true }],
  ['sequelize', sequelizeDriver],
  ['@sequelize/core', sequelizeDriver],
  ['sequelize-typescript', sequelizeDriver],
  ['typeorm', { members: ['DataSource'], declarations: ['typeorm'] }],
  ['drizzle-orm/node-postgres', drizzleDriver],
  ['drizzle-orm/postgres-js', drizzleDriver],
  ['drizzle-orm/mysql2', drizzleDriver],
  ['drizzle-orm/better-sqlite3', drizzleDriver],
  ['mongoose', { members: ['createConnection'], declarations: ['mongoose'], factory: true }],
  [
    'better-sqlite3',
    { members: ['Database'], declarations: ['better-sqlite3', '@types/better-sqlite3'], defaultExport: true },
  ],
  ...mikroOrmPackages.map((name): [string, DriverSpec] => [name, mikroOrmDriver]),
]);

// Method names a `module.member()` creation can end in; other property calls are skipped before any type lookup.
const creationMethods: ReadonlySet<string> = new Set([
  ...[...drivers.values()].flatMap((driver) => (driver.factory ? driver.members : [])),
  ...[...drivers.values()].flatMap((driver) => (driver.staticMethod ? [driver.staticMethod] : [])),
]);

// A package that also exports the creator as its default is created through a default import
// (`import OpenAI from 'openai'`) or a whole required module (`const Stripe = require('stripe')`).
function exportedName(exported: string | undefined, driver: DriverSpec): string | undefined {
  if (exported !== undefined && driver.members.includes(exported)) return exported;
  if (driver.defaultExport && (exported === 'default' || exported === '*')) return driver.members[0];
}

function staticCreation(target: Expression, checker: CheckerAdapter): DriverCreation | undefined {
  if (!ts.isPropertyAccessExpression(target)) return;
  const owner = importedMember(target.expression, checker);
  const driver = owner && drivers.get(owner.module);
  if (!owner || !driver?.staticMethod || driver.staticMethod !== target.name.text) return;
  const name = exportedName(owner.exported, driver);
  if (name !== undefined)
    return { module: owner.module, name: `${name}.${driver.staticMethod}`, driver, creator: target };
}

// The driver a `new X()` or `x()` creates, resolved through imports, or undefined for anything else.
function driverCreation(creation: CallExpression | NewExpression, checker: CheckerAdapter): DriverCreation | undefined {
  const target = unwrapExpression(creation.expression);
  const constructing = ts.isNewExpression(creation);
  const created = (!constructing && staticCreation(target, checker)) || directCreation(target, checker);
  if (!created || constructing === Boolean(created.driver.factory)) return;
  if (created.driver.opensConnection?.(creation, checker) === false) return;
  return created;
}

function directCreation(target: Expression, checker: CheckerAdapter): DriverCreation | undefined {
  const imported = importedMember(target, checker);
  const driver = imported && drivers.get(imported.module);
  if (!driver || driver.staticMethod) return;
  const name = exportedName(imported.exported, driver);
  if (name !== undefined) return { module: imported.module, name, driver, creator: target };
}

export { creationMethods, driverCreation, drivers, pgDriver };
export type { DriverSpec };
