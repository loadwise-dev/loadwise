// TypeScript inputs for static analysis only. Each positive has its own file so another call cannot satisfy it.
function loop(header, operation, rule = 'orm-query-in-loop', key = 'number') {
  return {
    rule,
    source: `${header}
export async function lookup(ids: ${key}[]) {
  const rows: unknown[] = [];
  for (const id of ids) rows.push(await ${operation});
  return rows;
}
`,
  };
}

function query(version, sample) {
  return { pins: [version], samples: { 'lookup.ts': sample } };
}

function sequelize(name) {
  return loop(`import { Model } from '${name}'; class User extends Model {}`, 'User.findByPk(id)');
}

const postgresTypes = { pg: '8.23.1', '@types/pg': '8.23.1' };
const drizzle = `import { eq } from 'drizzle-orm';
import { pgTable, integer } from 'drizzle-orm/pg-core';
import type { NodePgDatabase } from 'drizzle-orm/node-postgres';
const users = pgTable('users', { id: integer('id').primaryKey() });
declare const db: NodePgDatabase;`;
const prisma = `import postgres from '@prisma/orm-postgres/runtime';
import type { Contract } from '../contract';
declare const contract: Contract;
const db = postgres({ contract, url: 'postgres://localhost/example' });`;
const sqliteImports = `import sqlite from '@prisma/orm-sqlite/runtime';
import { contract } from '../contract';`;
const sqlite = `${sqliteImports}
const db = sqlite({ contract, path: ':memory:' });`;
const pool = "import mysql from 'mysql2/promise'; const pool = mysql.createPool({ host: 'localhost' });";

export const packages = {
  mysql2: {
    pins: ['3.27.0'],
    samples: {
      'pool.ts': loop(pool, "pool.query('select name from users where id = ?', [id])"),
      'connection.ts': loop(
        "import type { Connection } from 'mysql2/promise'; declare const db: Connection;",
        "db.execute('select name from users where id = ?', [id])",
      ),
      'pooled.ts': loop(
        "import type { PoolConnection } from 'mysql2/promise'; declare const db: PoolConnection;",
        "db.execute('select name from users where id = ?', [id])",
      ),
      'parallel.ts': {
        rule: 'orm-query-in-loop',
        source: `${pool}
export async function lookup(ids: number[]) {
  return Promise.all(ids.map(id => pool.query('select name from users where id = ?', [id])));
}`,
      },
      'callback.ts': {
        rule: 'orm-query-in-loop',
        source: `import mysql from 'mysql2';
const pool = mysql.createPool({ host: 'localhost' });
export function lookup(ids: number[]) {
  for (const id of ids) pool.query('select name from users where id = ?', [id], () => {});
}`,
      },
    },
  },
  'drizzle-orm': {
    pins: ['0.45.4', '1.0.0-rc.6'],
    peers: postgresTypes,
    samples: {
      'select.ts': loop(drizzle, 'db.select().from(users).where(eq(users.id, id))', 'drizzle-query-in-loop'),
      'remove.ts': {
        checker: 'rel',
        rule: 'drizzle-unfiltered-write',
        source: `${drizzle}\nexport async function remove() { await db.delete(users); }`,
      },
    },
  },
  '@prisma/orm-postgres': {
    pins: ['8.0.1'],
    peers: { ...postgresTypes, 'temporal-polyfill': '1.0.9' },
    samples: {
      'lookup.ts': loop(prisma, 'db.orm.public.User.first({ id })', 'prisma-query-in-loop'),
      'chain.ts': loop(prisma, 'db.orm.public.Post.where({ authorId: id }).all()', 'prisma-query-in-loop'),
      'count.ts': {
        rule: 'prisma-count-materialization',
        source: `${prisma}\nexport async function count() { return (await db.orm.public.Post.where({ status: 'draft' }).all()).length; }`,
      },
      'first.ts': {
        rule: 'prisma-first-materialization',
        source: `${prisma}\nexport async function first() { return await db.orm.public.Post.all().first(); }`,
      },
      'plans.ts': {
        forbidden: 'prisma-query-in-loop',
        source: `${prisma}
export function plans(ids: number[]) {
  return ids.map(id => db.sql.public.User.select('name').where((fields, fns) => fns.eq(fields.id, id)).build());
}`,
      },
    },
  },
  '@prisma/orm-sqlite': {
    pins: ['8.0.1-ea.0'],
    peers: { 'temporal-polyfill': '1.0.9' },
    samples: {
      'lookup.ts': loop(sqlite, 'db.orm.Post.first({ id })', 'prisma-query-in-loop'),
      'count.ts': {
        rule: 'prisma-count-materialization',
        source: `${sqlite}\nexport async function count() { return (await db.orm.Post.all()).length; }`,
      },
      'stale.ts': {
        checker: 'rel',
        rule: 'prisma-read-modify-write',
        source: `${sqlite}
export async function stale(id: number) {
  return db.transaction(async (tx) => {
    const post = await tx.orm.Post.first({ id });
    if (!post) return;
    await tx.orm.Post.where({ id }).updateFirst({ views: post.views + 1 });
  });
}`,
      },
      'escape.ts': {
        checker: 'rel',
        rule: 'prisma-transaction-client-escape',
        source: `${sqlite}
export async function escape(id: number) {
  return db.transaction(async (tx) => {
    const post = await tx.orm.Post.first({ id });
    if (post) await db.orm.Post.where({ id }).updateFirst({ title: 'changed' });
  });
}`,
      },
      'inside.ts': {
        checker: 'rel',
        forbidden: 'prisma-transaction-client-escape',
        source: `${sqlite}
export async function inside(id: number) {
  return db.transaction(async (tx) => {
    const post = await tx.orm.Post.first({ id });
    if (post) await tx.orm.Post.where({ id }).updateFirst({ title: 'changed' });
  });
}`,
      },
      'pool.ts': {
        rule: 'pool-created-per-request-or-item',
        source: `${sqliteImports}
export function repeated(ids: number[]) {
  return ids.map(() => sqlite({ contract, path: 'app.db' }));
}`,
      },
    },
  },
  typeorm: query(
    '1.1.4',
    loop(
      "import type { Repository } from 'typeorm'; declare const users: Repository<{ id: number }>;",
      'users.findOneBy({ id })',
    ),
  ),
  sequelize: query('6.37.8', sequelize('sequelize')),
  '@sequelize/core': query('7.0.0-alpha.48', sequelize('@sequelize/core')),
  mongoose: query(
    '9.13.6',
    loop(
      "import { model, Schema } from 'mongoose'; const User = model('User', new Schema({ name: String }));",
      'User.findById(id)',
      'orm-query-in-loop',
      'string',
    ),
  ),
  '@mikro-orm/core': query(
    '7.2.16',
    loop(
      "import type { EntityManager } from '@mikro-orm/core'; class User { id!: number } declare const em: EntityManager;",
      'em.findOne(User, { id })',
    ),
  ),
  knex: query(
    '3.3.0',
    loop("import knex from 'knex'; const db = knex({ client: 'pg' });", "db('users').where({ id }).first()"),
  ),
  kysely: query(
    '0.29.10',
    loop(
      "import type { Kysely } from 'kysely'; declare const db: Kysely<{ users: { id: number } }>;",
      "db.selectFrom('users').selectAll().where('id', '=', id).executeTakeFirst()",
    ),
  ),
  mongodb: query(
    '8.0.0',
    loop(
      "import type { MongoClient } from 'mongodb'; declare const db: MongoClient;",
      "db.db().collection('users').findOne({ key: id })",
    ),
  ),
  pg: {
    ...query(
      '8.23.1',
      loop(
        "import { Pool } from 'pg'; const pool = new Pool();",
        "pool.query('select name from users where id = $1', [id])",
        'pg-query-in-loop',
      ),
    ),
    peers: { '@types/pg': '8.23.1' },
  },
  postgres: query(
    '4.3.0',
    loop("import postgres from 'postgres'; const sql = postgres();", 'sql`select name from users where id = ${id}`'),
  ),
  ioredis: query(
    '6.2.0',
    loop(
      "import { Redis } from 'ioredis'; const client = new Redis();",
      "client.get('u:' + id)",
      'redis-command-in-loop',
    ),
  ),
  redis: query(
    '6.4.0',
    loop(
      "import { createClient } from 'redis'; const client = createClient();",
      "client.get('u:' + id)",
      'redis-command-in-loop',
    ),
  ),
};
