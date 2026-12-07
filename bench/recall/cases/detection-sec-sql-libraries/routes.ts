// Routes pass request input into raw SQL APIs of postgres.js, better-sqlite3, Kysely, MikroORM and
// Objection. Each injectable call has a bound or tagged counterpart that must stay quiet.
import express from 'express';
import postgres from 'postgres';
import Database from 'better-sqlite3';
import { sql as kyselySql } from 'kysely';
import { EntityManager } from '@mikro-orm/core';
import { raw } from 'objection';

const app = express();
const sql = postgres(process.env.DATABASE_URL);
const db = new Database('shop.db');
declare const em: EntityManager;

app.get('/customers', async (req, res) => {
  res.json(await sql.unsafe(`SELECT id FROM customers WHERE email = '${req.query.email}'`)); // expect: pg-dynamic-query-text
});

app.get('/customers/by-id', async (req, res) => {
  res.json(await sql`SELECT id FROM customers WHERE id = ${req.query.id}`); // clean: pg-dynamic-query-text
});

app.get('/products', (req, res) => {
  res.json(db.prepare(`SELECT id FROM products WHERE name = '${req.query.name}'`).all()); // expect: sqlite-dynamic-query-text
});

app.get('/products/by-category', (req, res) => {
  res.json(db.prepare('SELECT id FROM products WHERE category = ?').all(req.query.category)); // clean: sqlite-dynamic-query-text
});

app.get('/orders', (req, res) => {
  res.json(kyselySql.raw(`ORDER BY ${req.query.sort}`)); // expect: kysely-sql-raw-dynamic
});

app.get('/orders/recent', (req, res) => {
  res.json(kyselySql`WHERE customer_id = ${req.query.customer}`); // clean: kysely-sql-raw-dynamic
});

app.get('/invoices', async (req, res) => {
  res.json(await em.execute(`SELECT id FROM invoices WHERE number = '${req.query.number}'`)); // expect: mikro-orm-dynamic-query-text
});

app.get('/invoices/by-customer', async (req, res) => {
  res.json(await em.execute('SELECT id FROM invoices WHERE customer_id = ?', [req.query.customer])); // clean: mikro-orm-dynamic-query-text
});

app.get('/reviews', (req, res) => {
  res.json(raw(`lower(${req.query.column})`)); // expect: knex-raw-dynamic-text
});

app.get('/reviews/by-author', (req, res) => {
  res.json(raw('lower(author) = ?', [req.query.author])); // clean: knex-raw-dynamic-text
});

app.listen(3000);
