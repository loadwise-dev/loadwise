// Feed endpoints that page by offset. Positives take the offset straight from the query string;
// negatives cap it first.
import express from 'express';
import knex from 'knex';
import { Kysely } from 'kysely';
import { MongoClient } from 'mongodb';
import { createPool } from 'mysql2/promise';
import postgres from 'postgres';

const db = knex({ client: 'pg' });
const kysely = new Kysely<object>({});
const posts = new MongoClient(process.env.MONGO_URL ?? '').db().collection('posts');
const mysql = createPool(process.env.MYSQL_URL ?? '');
const sql = postgres(process.env.DATABASE_URL);
const MAX_OFFSET = 1000;
export const router = express.Router();

router.get('/kysely/feed', async (req, res) => {
  const offset = Number(req.query.offset) || 0;
  res.json(await kysely.selectFrom('posts').selectAll().orderBy('id').limit(20).offset(offset).execute()); // expect: orm-deep-offset
});

router.get('/kysely/feed/capped', async (req, res) => {
  const offset = Math.min(Number(req.query.offset) || 0, MAX_OFFSET);
  res.json(await kysely.selectFrom('posts').selectAll().orderBy('id').limit(20).offset(offset).execute()); // clean: orm-deep-offset
});

router.get('/mongo/feed', async (req, res) => {
  const skip = Number(req.query.offset) || 0;
  res.json(await posts.find({}, { skip, limit: 20 }).toArray()); // expect: orm-deep-offset
});

router.get('/mongo/feed/capped', async (req, res) => {
  const skip = Math.min(Number(req.query.offset) || 0, MAX_OFFSET);
  res.json(await posts.find({}).skip(skip).limit(20).toArray()); // clean: orm-deep-offset
});

router.get('/mysql/feed', async (req, res) => {
  const offset = Number(req.query.offset) || 0;
  const [rows] = await mysql.execute('SELECT id, title FROM posts ORDER BY id LIMIT ? OFFSET ?', [20, offset]); // expect: orm-deep-offset
  res.json(rows);
});

router.get('/mysql/feed/capped', async (req, res) => {
  const offset = Math.min(Number(req.query.offset) || 0, MAX_OFFSET);
  const [rows] = await mysql.execute('SELECT id, title FROM posts ORDER BY id LIMIT ? OFFSET ?', [20, offset]); // clean: orm-deep-offset
  res.json(rows);
});

router.get('/postgres/feed', async (req, res) => {
  const offset = Number(req.query.offset) || 0;
  res.json(await sql`select id, title from posts order by id limit 20 offset ${offset}`); // expect: orm-deep-offset
});

router.get('/knex/feed/capped', async (req, res) => {
  const offset = Math.min(Number(req.query.offset) || 0, MAX_OFFSET);
  res.json(await db('posts').orderBy('id').limit(20).offset(offset)); // clean: orm-deep-offset
});
