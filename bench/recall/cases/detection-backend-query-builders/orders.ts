// Order listing endpoints on Knex. The positive selects every column; the negative names the columns it returns.
import express from 'express';
import knex from 'knex';

const db = knex({ client: 'pg', connection: process.env.DATABASE_URL });
export const router = express.Router();

router.get('/orders', async (_req, res) => {
  const orders = await db('orders').select('*').where({ status: 'open' }).orderBy('id').limit(50); // expect: sql-select-star-in-query
  res.json(orders);
});

router.get('/orders/summary', async (_req, res) => {
  const orders = await db('orders').select('id', 'total', 'status').where({ status: 'open' }).orderBy('id').limit(50); // clean: sql-select-star-in-query
  res.json(orders);
});
