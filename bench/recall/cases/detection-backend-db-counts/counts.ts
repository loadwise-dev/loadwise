// List endpoints that count every matching row on each request. Positives return the total with a
// page; negatives skip the total, make it optional or only count for statistics.
import express from 'express';
import { EntityManager } from '@mikro-orm/core';
import knex from 'knex';
import { Kysely } from 'kysely';
import { Collection } from 'mongodb';
import { createPool } from 'mysql2/promise';
import { Model } from 'objection';

class Invoice {
  id!: number;
}
class Person extends Model {
  id!: number;
}
declare const em: EntityManager;
declare const orders: Collection<{ id: number }>;
const db = knex({ client: 'pg' });
const kysely = new Kysely<object>({});
const mysql = createPool(process.env.MYSQL_URL ?? '');
export const router = express.Router();

router.get('/mikro/invoices', async (_req, res) => {
  const [rows, total] = await em.findAndCount(Invoice, {}, { limit: 20 }); // expect: list-count-per-request
  res.json({ rows, total });
});

router.get('/mikro/invoices/rows', async (_req, res) => {
  const [rows, total] = await em.findAndCount(Invoice, {}, { limit: 20 }); // clean: list-count-per-request
  console.info(`invoices: ${total}`);
  res.json({ rows });
});

router.get('/mongo/orders', async (_req, res) => {
  const [rows, total] = await Promise.all([orders.find({}).limit(20).toArray(), orders.countDocuments({})]); // expect: list-count-per-request
  res.json({ rows, total });
});

router.get('/mongo/orders/optional', async (req, res) => {
  const rows = await orders.find({}).limit(20).toArray();
  const total = req.query.withTotal ? await orders.countDocuments({}) : undefined; // clean: list-count-per-request
  res.json({ rows, total });
});

router.get('/objection/people', async (_req, res) => {
  const page = await Person.query().page(0, 20); // expect: list-count-per-request
  res.json(page);
});

router.get('/objection/people/rows', async (_req, res) => {
  const { results, total } = await Person.query().page(0, 20); // clean: list-count-per-request
  console.info(`people: ${total}`);
  res.json(results);
});

router.get('/knex/users', async (_req, res) => {
  const [{ total }] = await db('users').count('* as total').where({ active: true }); // expect: list-count-per-request
  const rows = await db('users').where({ active: true }).limit(20);
  res.json({ rows, total });
});

router.get('/knex/users/by-role', async (_req, res) => {
  const counts = await db('users').count('* as total').groupBy('role'); // clean: list-count-per-request
  const rows = await db('users').limit(20);
  res.json({ rows, counts });
});

router.get('/kysely/users', async (_req, res) => {
  const { total } = await kysely
    .selectFrom('users')
    .select((eb) => eb.fn.countAll().as('total')) // expect: list-count-per-request
    .executeTakeFirstOrThrow();
  const rows = await kysely.selectFrom('users').selectAll().limit(20).execute();
  res.json({ rows, total });
});

router.get('/kysely/users/pets', async (_req, res) => {
  const rows = await kysely
    .selectFrom('users')
    .select((eb) =>
      eb
        .selectFrom('pets')
        .select((inner) => inner.fn.countAll().as('pets')) // clean: list-count-per-request
        .as('petCount'),
    )
    .limit(20)
    .execute();
  res.json({ rows });
});

router.get('/mysql/users', async (_req, res) => {
  const [rows] = await mysql.query('SELECT id FROM users LIMIT 20');
  const [[{ total }]] = await mysql.query('SELECT COUNT(*) AS total FROM users'); // expect: list-count-per-request
  res.json({ rows, total });
});

router.get('/mysql/users/stats', async (_req, res) => {
  const [[{ total }]] = await mysql.query('SELECT COUNT(*) AS total FROM users'); // clean: list-count-per-request
  res.json({ total });
});
