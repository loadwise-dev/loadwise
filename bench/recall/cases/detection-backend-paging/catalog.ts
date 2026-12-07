// Catalog list endpoints on query builders and drivers. Positives return every row; negatives cap,
// pin or aggregate the result.
import express from 'express';
import knex from 'knex';
import { Kysely } from 'kysely';
import { MongoClient } from 'mongodb';
import { createPool } from 'mysql2/promise';
import postgres from 'postgres';

const db = knex({ client: 'pg' });
const kysely = new Kysely<object>({});
const products = new MongoClient(process.env.MONGO_URL ?? '').db().collection('products');
const mysql = createPool(process.env.MYSQL_URL ?? '');
const sql = postgres(process.env.DATABASE_URL);
export const router = express.Router();

router.get('/knex/products', async (_req, res) => {
  res.json(await db('products').where('active', true).orderBy('name')); // expect: unbounded-list-query
});

router.get('/knex/products/page', async (_req, res) => {
  res.json(await db('products').where('active', true).orderBy('id').limit(50)); // clean: unbounded-list-query
});

router.get('/knex/products/:id', async (req, res) => {
  res.json(await db('products').where('id', req.params.id)); // clean: unbounded-list-query
});

router.get('/kysely/products', async (_req, res) => {
  res.json(await kysely.selectFrom('products').selectAll().orderBy('name').execute()); // expect: unbounded-list-query
});

router.get('/kysely/products/page', async (_req, res) => {
  res.json(await kysely.selectFrom('products').selectAll().orderBy('id').limit(50).execute()); // clean: unbounded-list-query
});

router.get('/mongo/products', async (_req, res) => {
  res.json(await products.find({ active: true }).sort({ name: 1 }).toArray()); // expect: unbounded-list-query
});

router.get('/mongo/products/page', async (_req, res) => {
  res.json(await products.find({ active: true }).sort({ _id: 1 }).limit(50).toArray()); // clean: unbounded-list-query
});

router.get('/mysql/products', async (_req, res) => {
  const [rows] = await mysql.query('SELECT id, name FROM products WHERE active = 1'); // expect: unbounded-list-query
  res.json(rows);
});

router.get('/mysql/products/count', async (_req, res) => {
  const [rows] = await mysql.query('SELECT count(*) AS total FROM products'); // clean: unbounded-list-query
  res.json(rows);
});

router.get('/postgres/products', async (_req, res) => {
  res.json(await sql`select id, name from products where active = ${true}`); // expect: unbounded-list-query
});

router.get('/postgres/products/page', async (_req, res) => {
  res.json(await sql`select id, name from products order by id limit 50`); // clean: unbounded-list-query
});
