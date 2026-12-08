// Order creation on a mysql2 pool, Knex and Kysely. The positives ask for LAST_INSERT_ID() in a second
// pool query, which can run on another connection; the negatives read the ID from the insert result or
// stay on one transaction.
import { createPool, type ResultSetHeader } from 'mysql2/promise';
import { knex } from 'knex';
import { Kysely, sql } from 'kysely';

const pool = createPool(process.env.DATABASE_URL ?? '');
const db = knex({ client: 'mysql2', connection: process.env.DATABASE_URL });
const kysely = new Kysely<object>({});

export async function createOrder(customerId: number) {
  await pool.query('INSERT INTO orders (customer_id) VALUES (?)', [customerId]);
  const [rows] = await pool.query('SELECT LAST_INSERT_ID() AS id'); // expect: mysql-last-insert-id-on-pool
  return rows[0].id;
}

export async function createOrderFromResult(customerId: number) {
  const [result] = await pool.query<ResultSetHeader>('INSERT INTO orders (customer_id) VALUES (?)', [customerId]);
  return result.insertId; // clean: mysql-last-insert-id-on-pool
}

export async function createInvoice(orderId: number) {
  await db('invoices').insert({ order_id: orderId });
  const [rows] = await db.raw('SELECT LAST_INSERT_ID() AS id'); // expect: mysql-last-insert-id-on-pool
  return rows[0].id;
}

export function createInvoiceInTransaction(orderId: number) {
  return db.transaction(async (trx) => {
    await trx('invoices').insert({ order_id: orderId });
    const [rows] = await trx.raw('SELECT LAST_INSERT_ID() AS id'); // clean: mysql-last-insert-id-on-pool
    return rows[0].id;
  });
}

export async function createShipment(orderId: number) {
  await kysely.insertInto('shipments').values({ order_id: orderId }).execute();
  const { rows } = await sql<{ id: number }>`SELECT LAST_INSERT_ID() AS id`.execute(kysely); // expect: mysql-last-insert-id-on-pool
  return rows[0].id;
}

export async function createShipmentFromResult(orderId: number) {
  const result = await kysely.insertInto('shipments').values({ order_id: orderId }).executeTakeFirstOrThrow();
  return result.insertId; // clean: mysql-last-insert-id-on-pool
}
