// Order writes inside transactions. Positives write through the outer handle; negatives use the transaction.
import { knex as connect } from 'knex';
import { connection, model } from 'mongoose';
import { Pool } from 'pg';
import postgres from 'postgres';

const knex = connect({});
const Order = model('Order');
const pool = new Pool();
const sql = postgres();

export async function placeKnexOrder(order: object, audit: object) {
  await knex.transaction(async (trx) => {
    await trx('orders').insert(order); // clean: orm-transaction-client-escape
    await knex('audit_log').insert(audit); // expect: orm-transaction-client-escape
  });
}

export async function placeMongooseOrder(order: object) {
  await connection.transaction(async (session) => {
    await Order.create(order, { session }); // clean: orm-transaction-client-escape
    await Order.updateOne({ status: 'draft' }, { status: 'placed' }); // expect: orm-transaction-client-escape
  });
}

export async function placePgOrder(orderId: number) {
  const client = await pool.connect();
  try {
    await client.query('BEGIN');
    await client.query('INSERT INTO orders (id) VALUES ($1)', [orderId]); // clean: orm-transaction-client-escape
    await pool.query('INSERT INTO audit_log (order_id) VALUES ($1)', [orderId]); // expect: orm-transaction-client-escape
    await client.query('COMMIT');
  } finally {
    client.release();
  }
}

export async function placePostgresOrder(orderId: number) {
  await sql.begin(async (tx) => {
    await tx`insert into orders (id) values (${orderId})`; // clean: orm-transaction-client-escape
    await sql`insert into audit_log (order_id) values (${orderId})`; // expect: orm-transaction-client-escape
  });
}
