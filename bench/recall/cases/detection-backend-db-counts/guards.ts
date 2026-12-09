// Nest guards that query the database before every handler. Positives sit in a globally registered
// guard; negatives run the same queries in a guard that is never registered.
import { APP_GUARD, CanActivate } from '@nestjs/common';
import { EntityManager } from '@mikro-orm/core';
import knex from 'knex';
import { Kysely } from 'kysely';
import { Collection } from 'mongodb';
import { createPool } from 'mysql2/promise';
import { Model } from 'objection';

class Session {
  id!: number;
}
class Account extends Model {
  id!: number;
}
declare const em: EntityManager;
declare const sessions: Collection<{ id: number }>;
declare const userId: number;
const db = knex({ client: 'pg' });
const kysely = new Kysely<object>({});
const mysql = createPool(process.env.MYSQL_URL ?? '');

export class SessionGuard implements CanActivate {
  async canActivate() {
    const mikro = await em.findOne(Session, { id: userId }); // expect: guard-query-per-request
    const mongo = await sessions.findOne({ id: userId }); // expect: guard-query-per-request
    const [sql] = await mysql.execute('SELECT id FROM sessions WHERE id = ?', [userId]); // expect: guard-query-per-request
    const typed = await kysely.selectFrom('sessions').selectAll().where('id', '=', userId).executeTakeFirst(); // expect: guard-query-per-request
    const built = await db('sessions').where({ id: userId }).first(); // expect: guard-query-per-request
    const account = await Account.query().findById(userId); // expect: guard-query-per-request
    return Boolean(mikro && mongo && sql && typed && built && account);
  }
}

export class DraftGuard implements CanActivate {
  async canActivate() {
    const mikro = await em.findOne(Session, { id: userId }); // clean: guard-query-per-request
    const mongo = await sessions.findOne({ id: userId }); // clean: guard-query-per-request
    const [sql] = await mysql.execute('SELECT id FROM sessions WHERE id = ?', [userId]); // clean: guard-query-per-request
    const typed = await kysely.selectFrom('sessions').selectAll().where('id', '=', userId).executeTakeFirst(); // clean: guard-query-per-request
    const built = await db('sessions').where({ id: userId }).first(); // clean: guard-query-per-request
    const account = await Account.query().findById(userId); // clean: guard-query-per-request
    return Boolean(mikro && mongo && sql && typed && built && account);
  }
}

export const providers = [{ provide: APP_GUARD, useClass: SessionGuard }];
