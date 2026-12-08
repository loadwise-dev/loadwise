// Unmanaged transactions, reserved connections and sessions. Positives can keep the connection on an error path; negatives end it on every path.
import { knex as createKnex } from 'knex';
import { Sequelize } from 'sequelize';
import postgres from 'postgres';
import { MongoClient } from 'mongodb';
import mysql from 'mysql2';

const knex = createKnex({ client: 'pg', connection: process.env.DATABASE_URL });
const sequelize = new Sequelize(process.env.DATABASE_URL ?? '');
const sql = postgres(process.env.DATABASE_URL);
const mongo = new MongoClient(process.env.MONGO_URL ?? '');
const pool = mysql.createPool({ uri: process.env.MYSQL_URL });

export async function markPaid(orderId: string): Promise<void> {
  const trx = await knex.transaction(); // expect: db-pool-client-not-released
  await trx('orders').where({ id: orderId }).update({ paid: true });
  await trx('ledger').insert({ orderId, kind: 'payment' });
  await trx.commit();
}

export async function refund(orderId: string): Promise<void> {
  const trx = await knex.transaction(); // clean: db-pool-client-not-released
  try {
    await knex('orders').where({ id: orderId }).update({ refunded: true }).transacting(trx);
    await trx.commit();
  } catch (error) {
    await trx.rollback(error);
    throw error;
  }
}

export async function renameUser(id: number, name: string): Promise<void> {
  const transaction = await sequelize.transaction(); // expect: db-pool-client-not-released
  await sequelize.query('UPDATE users SET name = ? WHERE id = ?', { replacements: [name, id], transaction });
  await transaction.commit();
}

export async function deleteUser(id: number): Promise<void> {
  const transaction = await sequelize.transaction(); // clean: db-pool-client-not-released
  try {
    await sequelize.query('DELETE FROM users WHERE id = ?', { replacements: [id], transaction });
    await transaction.commit();
  } catch (error) {
    await transaction.rollback();
    throw error;
  }
}

export async function nightlyTotals(): Promise<unknown[]> {
  const reserved = await sql.reserve(); // expect: db-pool-client-not-released
  await reserved`select pg_advisory_lock(42)`;
  return reserved`select sum(total) from orders`;
}

export async function weeklyTotals(): Promise<unknown[]> {
  const reserved = await sql.reserve(); // clean: db-pool-client-not-released
  try {
    return await reserved`select sum(total) from orders where created_at > now() - interval '7 days'`;
  } finally {
    reserved.release();
  }
}

export async function recordAudit(entry: object): Promise<void> {
  const session = mongo.startSession(); // expect: db-pool-client-not-released
  await session.withTransaction(async () => {
    await mongo.db().collection('audit').insertOne(entry, { session });
  });
}

export async function recordLogin(entry: object): Promise<void> {
  const session = mongo.startSession(); // clean: db-pool-client-not-released
  try {
    await session.withTransaction(async () => {
      await mongo.db().collection('logins').insertOne(entry, { session });
    });
  } finally {
    await session.endSession();
  }
}

export function touchUser(id: number): void {
  // expect-next: db-pool-client-not-released
  pool.getConnection((error, connection) => {
    if (error) throw error;
    connection.query('UPDATE users SET seen_at = NOW() WHERE id = ?', [id], () => undefined);
  });
}

export function touchOrder(id: number): void {
  // clean-next: db-pool-client-not-released
  pool.getConnection((error, connection) => {
    if (error) throw error;
    connection.query('UPDATE orders SET seen_at = NOW() WHERE id = ?', [id], () => connection.release());
  });
}
